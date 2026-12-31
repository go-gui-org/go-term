package term

import (
	"bytes"
	"compress/zlib"
	"encoding/base64"
	"encoding/binary"
	"hash/crc32"
	"image"
	"image/png"
	"io"
	"os"
	"strconv"
)

// kittyEntry is one entry in the off-screen image store (kittyStore).
type kittyEntry struct {
	path string
	w, h int // pixel dimensions of the stored image
}

// kittyPending is an in-flight chunked transmission (m=1 seen, m=0 not yet).
// The opening chunk carries the control data — format, pixel dimensions,
// action — and the continuation chunks carry only `m=` and payload, so the
// opening params have to be remembered here or the final chunk decodes with
// protocol defaults (f=32, s=0, v=0) and the image is silently dropped.
type kittyPending struct {
	params    kgpParams
	b64       []byte
	seq       uint64 // insertion order, for oldest-first eviction
	truncated bool   // maxKittyImageBytes was hit; suppresses repeat logging
}

// dispatchAPC processes a completed APC sequence (ESC _ payload ESC \).
// Only the Kitty Graphics Protocol (payload starting with 'G') is handled;
// everything else is silently dropped.
func (p *parser) dispatchAPC() {
	// A payload that hit maxAPCBytes is missing its tail. The KGP control
	// data leads the payload, so a truncated chunk can still parse — and
	// then act on parameters whose payload never arrived. Drop it like the
	// OSC and DCS paths do.
	if p.apcTrunc {
		return
	}
	if len(p.apc) < 1 || p.apc[0] != 'G' {
		return
	}
	p.handleKittyGraphics(p.apc[1:])
}

// kgpParams holds the decoded key=value pairs from a KGP escape.
type kgpParams struct {
	deleteOp string // d=: delete specifier (when a=d)
	format   int    // f=: 32 RGBA, 24 RGB, 100 PNG; default 32
	widthPx  int    // s=: pixel width for raw formats
	heightPx int    // v=: pixel height for raw formats
	quiet    int    // q=: 0 reply always, 1 suppress OK, 2 always suppress
	imageID  uint32 // i=: image id (0 = anonymous)
	action   byte   // a=: 't' transmit, 'T' transmit+display, 'p' place, 'q' query, 'd' delete; default 'T'
	medium   byte   // t=: 'd' direct (default), 'f' file, 't' temp-file, 's' shared-memory
	more     bool   // m=: true when m=1 (more chunks follow)
	noCursor bool   // C=: true when C=1 (place without moving the cursor)
	// zlib is o=z: the decoded payload is RFC 1950 zlib data and must be
	// inflated before the format decode. ttt sends all its images this way.
	zlib bool
	// cols/rows are the c=/r= cell footprint the client asked for; 0 means
	// "unspecified, derive from the pixel size". Lowercase, and unrelated to
	// C= above.
	cols int
	rows int
	// placeID is p=, the placement id. Only meaningful for virtual placements,
	// where the placeholder cells can name it via their underline color.
	placeID uint32
	// virtual is U=1: create a *virtual* placement instead of putting the
	// image on screen. Nothing is drawn until the client writes U+10EEEE
	// placeholder cells naming the image — see grid_virtual.go.
	virtual bool
	// featureQuery is e=T on an a=q command: the client asks which of the keys
	// it sent are supported, not only whether the protocol is.
	featureQuery bool
	// colsOver/rowsOver mean that c= or r= was above MaxGridDim and was
	// clamped. A feature reply leaves such a key out: it must not report a
	// value that the client did not send.
	colsOver, rowsOver bool
}

// parseIntKV parses a KGP integer key=value, logging on error.
// The bool indicates success; callers skip the assignment on false
// so the field retains its default.
func parseIntKV(val string, key byte) (int, bool) {
	n, err := strconv.Atoi(val)
	if err != nil {
		debugf("KGP bad %c= value %q: %v", key, val, err)
		return 0, false
	}
	return n, true
}

// parseUint32KV parses a KGP uint32 key=value, logging on error.
// The bool indicates success; callers skip the assignment on false
// so the field retains its default.
func parseUint32KV(val string, key byte) (uint32, bool) {
	n, err := strconv.ParseUint(val, 10, 32)
	if err != nil {
		debugf("KGP bad %c= value %q: %v", key, val, err)
		return 0, false
	}
	return uint32(n), true
}

// handleKittyGraphics parses a Kitty Graphics Protocol payload (bytes after
// the leading 'G') and dispatches the appropriate action.
func (p *parser) handleKittyGraphics(payload []byte) {
	params, rawB64 := splitKGPPayload(payload)

	switch params.action {
	case 'q':
		if params.featureQuery {
			p.kittyReplyFeatures(params)
			return
		}
		// A query answers as the real transmission would, so a client does
		// not pick a medium that a=t / a=T then refuses.
		p.kittyReply(params.imageID, params.quiet, kittyMediumSupported(params.medium))
	case 't', 'T':
		// Reject explicitly so the client doesn't hang waiting for a response.
		if !kittyMediumSupported(params.medium) {
			p.kittyReply(params.imageID, params.quiet, false)
			return
		}
		// Accumulate raw base64 text; decode only at end of chunks.
		p.kittyAccumulate(params, rawB64)
	case 'p':
		p.kittyPlace(params)
	case 'd':
		p.kittyDeleteID(params.imageID, params.deleteOp)
		p.kittyReply(params.imageID, params.quiet, true)
	default:
		// Unknown action: reply with error so the client doesn't hang.
		p.kittyReply(params.imageID, params.quiet, false)
	}
}

// kittyMediumSupported reports whether go-term can read a transmission sent with
// this t= value. Only direct data ('d') is implemented. File ('f'), temp-file
// ('t') and shared-memory ('s') media let terminal output name host resources to
// read. The query and transmit paths both use this, so they cannot disagree.
func kittyMediumSupported(medium byte) bool {
	return medium == 'd'
}

// splitKGPPayload splits a raw KGP body (after 'G') into parsed params and
// the raw base64 payload. Format: "k=v,k=v,...;base64data".
func splitKGPPayload(payload []byte) (kgpParams, []byte) {
	params := kgpParams{action: 'T', format: 32, medium: 'd'}

	semi := -1
	for i, b := range payload {
		if b == ';' {
			semi = i
			break
		}
	}
	var kvSection, b64Section []byte
	if semi >= 0 {
		kvSection = payload[:semi]
		b64Section = payload[semi+1:]
	} else {
		kvSection = payload
	}

	for len(kvSection) > 0 {
		end := len(kvSection)
		for i, b := range kvSection {
			if b == ',' {
				end = i
				break
			}
		}
		kv := kvSection[:end]
		if end < len(kvSection) {
			kvSection = kvSection[end+1:]
		} else {
			kvSection = nil
		}
		if len(kv) < 3 || kv[1] != '=' {
			continue
		}
		key := kv[0]
		val := string(kv[2:])
		switch key {
		case 'a':
			if len(val) == 1 {
				params.action = val[0]
			}
		case 'f':
			if n, ok := parseIntKV(val, 'f'); ok {
				params.format = n
			}
		case 't':
			if len(val) == 1 {
				params.medium = val[0]
			}
		case 's':
			if n, ok := parseIntKV(val, 's'); ok {
				params.widthPx = n
			}
		case 'v':
			if n, ok := parseIntKV(val, 'v'); ok {
				params.heightPx = n
			}
		case 'm':
			params.more = val == "1"
		case 'o':
			// z (zlib) is the only compression the spec defines. Any other
			// value is left unset, so the decode fails and the client gets an
			// error instead of a picture made of compressed bytes.
			params.zlib = val == "z"
		case 'C':
			// Cursor movement policy. C=1 means "do not move the cursor";
			// any other value (including the C=0 default) leaves the normal
			// post-placement movement in place. Note the key is case-
			// sensitive: lowercase 'c' is the placement column count, which
			// this parser does not implement.
			params.noCursor = val == "1"
		case 'U':
			// Unicode placeholder placement. U=1 makes the placement virtual:
			// no cells, no cursor movement, nothing on screen until the client
			// prints U+10EEEE placeholder cells.
			params.virtual = val == "1"
		case 'c':
			// Placement width in cells. Lowercase — C= above is the cursor
			// movement policy, and the two are unrelated. Clamped here rather
			// than downstream: kgpCellRect derives the missing dimension by
			// multiplying this out in float64, and an unclamped c= turns that
			// into a float too large to convert back to int.
			if n, ok := parseIntKV(val, 'c'); ok && n >= 0 {
				params.cols = min(n, MaxGridDim)
				params.colsOver = n > MaxGridDim
			}
		case 'r':
			if n, ok := parseIntKV(val, 'r'); ok && n >= 0 {
				params.rows = min(n, MaxGridDim)
				params.rowsOver = n > MaxGridDim
			}
		case 'p':
			if n, ok := parseUint32KV(val, 'p'); ok {
				params.placeID = n
			}
		case 'i':
			if n, ok := parseUint32KV(val, 'i'); ok {
				params.imageID = n
			}
		case 'q':
			if n, ok := parseIntKV(val, 'q'); ok {
				params.quiet = n
			}
		case 'd':
			params.deleteOp = val
		case 'e':
			// T is the only query type handled. Others keep the plain OK, which
			// the spec reads as "not supported".
			params.featureQuery = val == "T"
		}
	}
	return params, b64Section
}

// kittyAccumulate appends raw base64 chunk text for the given image ID.
// Per the KGP spec, chunks are concatenated as base64 text then decoded
// once at the end (m=0), so splits at arbitrary byte boundaries are valid.
// When m=0, decodes the assembled base64, writes PNG, optionally places.
func (p *parser) kittyAccumulate(params kgpParams, rawB64 []byte) {
	id := params.imageID
	// Continuation chunks carry no i= key. Route them to the transmission the
	// opening chunk started rather than to anonymous id 0, which would mix two
	// concurrent transfers together.
	if id == 0 && p.kittyOpenID != 0 {
		id = p.kittyOpenID
	}
	// A transmission refused at its opening chunk keeps its slot in kittyOpenID
	// so that its payload-only continuations are dropped here. Without this they
	// route to the *previous* open id and either resurrect the refused image
	// under anonymous id 0 or corrupt an unrelated in-flight transfer.
	if p.kittyOpenDropped && id == p.kittyOpenID {
		if !params.more {
			p.kittyOpenID = 0
			p.kittyOpenDropped = false
		}
		return
	}

	pend, known := p.kittyChunks[id]

	// A self-contained transmission — no m=1 opened this id and none opens it
	// now — decodes straight from the chunk in hand. Keeping it out of the
	// pending table matters: otherwise a table filled by abandoned chunked
	// transfers would swallow ordinary single-shot images.
	if !known && !params.more {
		params.imageID = id
		p.kittyFinish(params, id, rawB64)
		return
	}

	if !known {
		// Opening chunk: its control data governs the whole transmission, so
		// record it *before* looking at the payload. The spec allows an opener
		// that carries control data only — no ';' section at all — and chafa
		// sends exactly that (`a=T,f=32,s=…,v=…,m=1,q=2` then payload-only
		// continuations). Deferring the record until a chunk had payload lost
		// the opener's f=/s=/v=/q=, so the final decode saw width 0, returned
		// nil, and the whole image came back EINVAL.
		if p.kittyChunks == nil {
			p.kittyChunks = make(map[uint32]kittyPending)
		}
		// A raw transmission states its pixel dimensions up front. Reject an
		// oversize one here rather than buffering tens of MB of base64 that
		// kittyRawToNRGBA is going to refuse anyway.
		if (params.format == 32 || params.format == 24) &&
			(params.widthPx > maxSixelWidth || params.heightPx > maxSixelHeight) {
			debugf("KGP image %d×%d exceeds %d×%d, rejected",
				params.widthPx, params.heightPx, maxSixelWidth, maxSixelHeight)
			p.kittyRefuse(id, params)
			return
		}
		// Make room when the pending table is full. Refusing the *new* id
		// instead would let a stream that opens many m=1 transmissions and
		// never finalises them deny every later image for the life of the
		// pane: nothing expires a pending entry, so the table would never
		// drain. Dropping the oldest keeps the table self-healing, and an
		// abandoned transfer is exactly the one an eviction should take.
		//
		// This sits after every check that can still refuse the opener: an
		// opener that never occupies a slot must not cost a bystander its
		// own, or a stream of refused requests evicts one legitimate
		// in-flight transfer apiece.
		if len(p.kittyChunks) >= maxKittyPendingChunks {
			p.evictOldestPending()
		}
		pend.params = params
		// Start from the spare buffer the last transfer left, so a stream of
		// images does not grow a new buffer (by repeated doubling) per image.
		pend.b64, p.kittyB64Spare = p.kittyB64Spare[:0], nil
		p.putKittyPending(id, pend)
	}
	if len(rawB64) > 0 {
		// Two ceilings: one transmission may not exceed maxKittyImageBytes, and
		// all in-flight transmissions together may not exceed
		// maxKittyPendingBytes — otherwise maxKittyPendingChunks abandoned
		// transfers could each sit on a full-size buffer.
		if len(pend.b64)+len(rawB64) > maxKittyImageBytes ||
			p.kittyPendingBytes+len(rawB64) > maxKittyPendingBytes {
			// Silently truncating leaves the client staring at nothing when it
			// asked for quiet (q=2), so leave a trace for whoever debugs it —
			// once per transmission, not once per dropped chunk.
			if !pend.truncated {
				debugf("KGP transmission %d exceeds the %d-byte per-image "+
					"or %d-byte total base64 budget, truncated",
					id, maxKittyImageBytes, maxKittyPendingBytes)
				pend.truncated = true
				p.putKittyPending(id, pend)
			}
		} else {
			pend.b64 = append(pend.b64, rawB64...)
			p.putKittyPending(id, pend)
		}
	}
	// Reaching here means this id is being accepted, so it owns the open slot
	// outright — any earlier refusal it might have inherited is over.
	p.kittyOpenDropped = false
	if params.more {
		p.kittyOpenID = id
		return
	}
	p.kittyOpenID = 0
	p.dropKittyPending(id)

	// Decode with the opening chunk's control data — q= included, since
	// continuation chunks do not repeat it and a client that opened with q=2
	// expects silence. A closing chunk that states its own non-zero q= still
	// wins; 0 is indistinguishable from absent, so it cannot un-quiet.
	quiet := pend.params.quiet
	if params.quiet != 0 {
		quiet = params.quiet
	}
	params = pend.params
	params.quiet = quiet
	params.imageID = id
	if pend.truncated {
		// A truncated buffer cannot decode to anything but garbage, so skip the
		// decode rather than spend a second full-size allocation and an image
		// decode on it. The client still gets its answer.
		p.kittyReply(id, params.quiet, false)
		return
	}
	p.kittyFinish(params, id, pend.b64)
	// kittyFinish keeps no reference to the base64 (every decode copies out of
	// it), so the buffer can serve the next transfer.
	p.kittyB64Spare = keepKittySpare(pend.b64)
}

// keepKittySpare returns buf emptied for reuse, or nil when it is too large to keep
// (maxKittySpareBytes).
func keepKittySpare(buf []byte) []byte {
	if cap(buf) > maxKittySpareBytes {
		return nil
	}
	return buf[:0]
}

// putKittyPending stores pend under id, keeping kittyPendingBytes in step with
// the table. Every write to kittyChunks outside the tests goes through here (or
// dropKittyPending) so the aggregate byte count cannot drift from the map.
func (p *parser) putKittyPending(id uint32, pend kittyPending) {
	prev, existed := p.kittyChunks[id]
	p.kittyPendingBytes += len(pend.b64) - len(prev.b64)
	if existed {
		pend.seq = prev.seq // an update keeps the transfer's place in line
	} else {
		p.kittyPendingSeq++
		pend.seq = p.kittyPendingSeq
	}
	p.kittyChunks[id] = pend
}

// evictOldestPending drops the least recently opened in-flight transmission.
// Linear over at most maxKittyPendingChunks entries, which is cheaper than a
// second ordering structure for a map that is almost always tiny — the same
// trade the virtual-placement store makes (see evictOldestVirtual).
func (p *parser) evictOldestPending() {
	var (
		oldestID  uint32
		oldestSeq uint64
		found     bool
	)
	for id, pend := range p.kittyChunks {
		if !found || pend.seq < oldestSeq {
			oldestID, oldestSeq, found = id, pend.seq, true
		}
	}
	if !found {
		return
	}
	// Tell the evicted transfer's client the transfer is dead rather than
	// leaving it waiting on a response that can never come — the same courtesy
	// kittyRefuse pays a transmission rejected at its opening chunk.
	p.kittyReply(oldestID, p.kittyChunks[oldestID].params.quiet, false)
	p.dropKittyPending(oldestID)
	// The open slot is deliberately left alone. Eviction only ever runs from
	// the opening chunk of a *new* transmission, which claims the slot on its
	// way out, so the evicted transfer's payload-only continuations follow the
	// new one. That is the protocol's own rule — chunks of two images may not
	// interleave — not a case this code can recover.
}

// kittyResetTransfers drops every in-flight chunked transmission and the open
// slot with them. Used by RIS.
func (p *parser) kittyResetTransfers() {
	p.kittyChunks = nil
	p.kittyPendingBytes = 0
	p.kittyOpenID = 0
	p.kittyOpenDropped = false
}

// kittyDropStore empties the off-screen image store and removes the PNG each
// entry owns. Used by the data-freeing KGP delete (uppercase d=) and by RIS.
//
// Each file goes out through releaseStoreFile, which also drops the
// placements drawing it — including the parked main-screen list, which the
// d=A caller does not touch. A d=A issued from the alt screen would otherwise
// remove the PNGs and leave the parked placements to draw dead paths on
// ExitAlt. The entry is deleted before the release so the store no longer
// counts itself as a user of the file.
func (p *parser) kittyDropStore() {
	for id, e := range p.kittyStore {
		delete(p.kittyStore, id)
		p.releaseStoreFile(e.path)
	}
	p.kittyStore = nil
}

// dropKittyPending removes id's pending state and returns its bytes to the
// shared budget.
func (p *parser) dropKittyPending(id uint32) {
	p.kittyPendingBytes -= len(p.kittyChunks[id].b64)
	if p.kittyPendingBytes < 0 {
		// Only reachable if something bypassed putKittyPending; clamp rather
		// than let a negative count hand out unbounded headroom.
		p.kittyPendingBytes = 0
	}
	delete(p.kittyChunks, id)
}

// kittyRefuse rejects a transmission at its opening chunk: it answers the
// client so it doesn't wait on a dead transfer, and — when the chunk left the
// transfer open (m=1) — marks the id so the payload-only continuations still
// coming are discarded instead of being attributed to another transmission.
func (p *parser) kittyRefuse(id uint32, params kgpParams) {
	p.kittyReply(id, params.quiet, false)
	if params.more {
		p.kittyOpenID = id
		p.kittyOpenDropped = true
	}
}

// kittyFinish decodes one complete transmission's base64 text, stores the
// resulting PNG under id when id is non-zero, and places it when the action
// asks for it. params must already carry the *opening* chunk's control data.
func (p *parser) kittyFinish(params kgpParams, id uint32, assembledB64 []byte) {
	var raw []byte
	if len(assembledB64) > 0 {
		// Decode []byte directly to avoid a string copy of a potentially large buffer.
		// len(assembledB64) is always a safe upper bound for both padded and raw
		// base64 (raw with len%4!=0 decodes to more bytes than StdEncoding.DecodedLen
		// estimates, which would silently truncate the output).
		//
		// The buffer is the parser's spare when it is large enough. raw does not
		// outlive this call: the decoders copy out of it and the pass-through
		// writes it to a file before returning.
		dst := p.kittyRawSpare
		if cap(dst) < len(assembledB64) {
			dst = make([]byte, len(assembledB64))
		}
		dst = dst[:len(assembledB64)]
		defer func() { p.kittyRawSpare = keepKittySpare(dst) }()
		n, err := base64.StdEncoding.Decode(dst, assembledB64)
		if err != nil {
			n, err = base64.RawStdEncoding.Decode(dst, assembledB64)
		}
		if err == nil {
			raw = dst[:n]
		}
	}

	if params.zlib && raw != nil {
		raw = kittyInflate(raw, kittyInflateLimit(params))
	}
	path, w, h := p.kittyPNGPassThrough(params, raw)
	if path == "" {
		img := p.kittyDecodeImage(params, raw)
		if img == nil {
			p.kittyReply(id, params.quiet, false)
			return
		}
		path = encodePNGFile(img, p.graphicsDir)
		if path == "" {
			p.kittyReply(id, params.quiet, false)
			return
		}
		b := img.Bounds()
		w, h = b.Dx(), b.Dy()
	}

	if id != 0 {
		p.kittyStoreImage(id, path, w, h)
	}

	if params.action == 'T' || id == 0 {
		if !p.kittyDisplay(path, w, h, id, params) {
			p.kittyReply(id, params.quiet, false)
			return
		}
	}

	p.kittyReply(id, params.quiet, true)
}

// kittyPNGPassThrough writes a client's PNG to the graphics directory as it came,
// without decoding it to pixels and encoding it again. It returns the file path and
// the size from the PNG header, or "" when the transmission must take the full decode
// in kittyFinish instead.
//
// A video player (timg) sends one full-window PNG per frame. The full path costs a Go
// PNG decode and a Go PNG encode per frame on the reader goroutine, under Grid.Mu, and
// the renderer then decodes the file a third time. The encode alone took most of a
// 60 Hz frame budget on a 1280x768 frame.
//
// Only q=2 takes this path, because only the full decode can send the EINVAL reply for
// a corrupt PNG body. The chunk structure and CRCs are still checked
// (pngChunksComplete), so a PNG that is cut off goes to the full path, which refuses
// it and keeps the image already stored under the id. A payload that is not a PNG,
// or is larger than maxSixelWidth x maxSixelHeight, is also refused as before.
func (p *parser) kittyPNGPassThrough(params kgpParams, raw []byte) (string, int, int) {
	if params.format != 100 || params.quiet != 2 || len(raw) == 0 {
		return "", 0, 0
	}
	if !pngChunksComplete(raw) {
		// Cut off or damaged: the full decode refuses it, and the image already stored
		// under this id stays, as in kitty.
		return "", 0, 0
	}
	cfg, err := png.DecodeConfig(bytes.NewReader(raw))
	if err != nil || cfg.Width <= 0 || cfg.Height <= 0 ||
		cfg.Width > maxSixelWidth || cfg.Height > maxSixelHeight {
		// Not a PNG (f=100 also accepts any format decodeImageBytes knows) or too
		// large: the full path decides, and refuses what it cannot draw.
		return "", 0, 0
	}
	path := writePNGBytesFile(raw, p.graphicsDir)
	if path == "" {
		return "", 0, 0
	}
	return path, cfg.Width, cfg.Height
}

// pngChunksComplete reports whether raw is a PNG whose chunks are all present and
// intact: the signature, then chunks whose lengths stay inside raw and whose CRCs
// match, with at least one IDAT and an IEND at the end. It reads no pixel data, so it
// costs one CRC pass over the bytes. png.DecodeConfig reads only the signature and
// IHDR, so a PNG cut off after its header passes that check; this one refuses it.
func pngChunksComplete(raw []byte) bool {
	const sig = "\x89PNG\r\n\x1a\n"
	if len(raw) < len(sig) || string(raw[:len(sig)]) != sig {
		return false
	}
	sawIDAT := false
	for i := len(sig); ; {
		if len(raw)-i < 12 { // length + type + CRC
			return false
		}
		n := binary.BigEndian.Uint32(raw[i:])
		if uint64(n) > uint64(len(raw)-i-12) {
			return false
		}
		body := raw[i+4 : i+8+int(n)] // type + data, what the CRC covers
		end := i + 8 + int(n)
		if crc32.ChecksumIEEE(body) != binary.BigEndian.Uint32(raw[end:]) {
			return false
		}
		switch string(body[:4]) {
		case "IDAT":
			sawIDAT = true
		case "IEND":
			return sawIDAT
		}
		i = end + 4
	}
}

// kittyDisplay shows the image at path: normally by registering a placement at
// the cursor and moving the cursor past it (kittyCursorPastImage), or — when
// the client asked for a virtual placement (U=1) — by recording it in the
// grid's virtual store, where it waits for placeholder cells to name it.
// noCursor (C=1) skips the advance, leaving the client's own positioning
// intact. Shared by the display half of a transmission (a=T) and the place
// action (a=p), so the cursor and footprint policies have one home rather than
// one per call site. Reports false when the request was rejected.
func (p *parser) kittyDisplay(
	path string, widthPx, heightPx int, id uint32, params kgpParams,
) bool {
	cols, rows := kgpCellRect(params.cols, params.rows,
		widthPx, heightPx, p.g.CellPxW, p.g.CellPxH)

	if params.virtual {
		// A virtual placement is addressed only by its image id, so one
		// without an i= key can never be displayed. It is refused; with no id
		// the refusal sends no reply (kittyReplyMsg), but nothing is stored.
		if id == 0 {
			return false
		}
		if cols <= 0 || rows <= 0 {
			// Neither c= nor r= was given. The spec expects both for a virtual
			// placement; fall back to the pixel-derived footprint so a client
			// that omits them still gets a sensibly sized image.
			cols, rows = p.g.cellsForPixels(widthPx, heightPx)
		}
		p.g.addVirtualImage(id, virtualImage{
			Src: path, WidthPx: widthPx, HeightPx: heightPx,
			Cols: cols, Rows: rows, PlacementID: params.placeID,
		})
		return true
	}

	originC := p.g.viewCol() // where addGraphicCells anchors the placement
	placedCols, placedRows := p.g.AddGraphicKitty(path, widthPx, heightPx, cols, rows, id)
	if params.action == 'T' && id != 0 && placedRows > 0 {
		// Only a re-transmission replaces the older placement on the same rectangle.
		// Kitty makes a new placement for every a=p that names no placement id, and
		// two copies of a semi-transparent image draw darker than one.
		p.g.dropCoveredKittyPlacements(len(p.g.Graphics) - 1)
	}
	if params.noCursor || placedRows <= 0 {
		return true
	}
	p.kittyCursorPastImage(originC, placedCols, placedRows)
	return true
}

// kittyCursorPastImage moves the cursor past a placement the way kitty does: right by
// the image's column count and down by its row count minus one, so the cursor ends
// just right of the image on its last row. When that is past the right edge it wraps
// to the first column of the next line. Rows past the bottom margin scroll, as a
// Newline does. This is kitty's handle_put_command (graphics.c) plus the bounds fix-up
// in screen_handle_graphics_command (screen.c).
//
// The exact row matters to clients that draw over their last image. timg plays a video
// as ESC[<rows>A + image + "\n" per frame; that returns to the frame's first row only
// when the cursor ended on the image's last row. One Newline per image row (the old
// policy here) put each frame one row lower and scrolled the screen once per frame.
func (p *parser) kittyCursorPastImage(originC, cols, rows int) {
	for range rows - 1 {
		p.g.Newline()
	}
	if c := originC + cols; c < p.g.Cols {
		p.g.MoveCursor(p.g.CursorR, c)
		return
	}
	p.g.CarriageReturn()
	p.g.Newline()
}

// kittyStoreImage records the PNG at path in the off-screen store under id,
// evicting one entry first when the store is at capacity.
//
// Re-transmitting an id replaces its entry, and the PNG the old entry owned is
// released with it. A client that animates by re-sending one id would
// otherwise leave one file per frame in the graphics directory for the life of
// the pane, bounded by disk rather than by maxKittyStoreEntries.
func (p *parser) kittyStoreImage(id uint32, path string, w, h int) {
	if p.kittyStore == nil {
		p.kittyStore = make(map[uint32]kittyEntry)
	}
	prev, replacing := p.kittyStore[id]
	// Only a *new* key grows the store, so a replacement must not evict a
	// bystander (mirrors addVirtualImage).
	if !replacing && len(p.kittyStore) >= maxKittyStoreEntries {
		p.evictKittyStore()
	}
	p.kittyStore[id] = kittyEntry{path: path, w: w, h: h}
	if replacing && prev.path != path {
		// The id's placements survive a re-transmission and now show the new
		// picture — Kitty's semantics, and the only thing that keeps a
		// virtual placement alive: nothing re-creates one but a fresh a=p,
		// so deleting it here would blank the placeholder cells for good.
		// Retargeting first also empties the old path of users, so the
		// release below only removes the file.
		p.g.retargetGraphicsSrc(prev.path, path, w, h)
		p.releaseStoreFile(prev.path)
	}
}

// evictKittyStore frees one slot. Eviction prefers an image not currently on
// screen so a visible picture's file doesn't vanish under the renderer, but
// falls back to any entry — otherwise the store would freeze permanently once
// every stored image is displayed.
func (p *parser) evictKittyStore() {
	// Id 0 is never stored (kittyFinish stores only a non-zero id), so it is
	// free to mean "no fallback chosen yet".
	var (
		fallbackID uint32
		fallback   kittyEntry
	)
	for evictID, e := range p.kittyStore {
		if p.g.graphicsUseSrc(e.path) {
			if fallbackID == 0 {
				fallbackID, fallback = evictID, e
			}
			continue
		}
		delete(p.kittyStore, evictID)
		p.releaseStoreFile(e.path)
		return
	}
	if fallbackID == 0 {
		return
	}
	delete(p.kittyStore, fallbackID)
	p.releaseStoreFile(fallback.path)
}

// releaseStoreFile removes the PNG at path now that the entry owning it is
// gone, and drops the placements drawing it — the renderer would otherwise
// keep reaching for a dead path.
//
// The file survives when another store entry still names it. encodePNGFile
// names a file after its content, so two ids transmitted the same picture
// share one path on disk, and removing it for one of them would leave the
// other pointing at nothing.
func (p *parser) releaseStoreFile(path string) {
	if path == "" || p.storeUsesSrc(path) {
		return
	}
	// Best-effort removal; failure only leaves a stray temp PNG behind.
	_ = os.Remove(path)
	p.g.deleteGraphicsBySrc(path)
}

// storeUsesSrc reports whether any store entry owns the file at path.
func (p *parser) storeUsesSrc(path string) bool {
	for _, e := range p.kittyStore {
		if e.path == path {
			return true
		}
	}
	return false
}

// kittyPlace retrieves a previously transmitted image by id and renders
// it at the current cursor position. C=1 (noCursor) suppresses the cursor
// advance so the caller's own positioning survives the placement.
func (p *parser) kittyPlace(params kgpParams) {
	id, quiet := params.imageID, params.quiet
	e, ok := p.kittyStore[id] // a nil map reads as empty
	if !ok || e.path == "" {
		// ENOENT, not EINVAL: the spec's code for "no image with this id", which
		// tells the client to transmit it again rather than give up.
		p.kittyReplyMsg(id, quiet, "ENOENT:image not found")
		return
	}
	if !p.kittyDisplay(e.path, e.w, e.h, id, params) {
		p.kittyReply(id, quiet, false)
		return
	}
	p.kittyReply(id, quiet, true)
}

// kittyDeleteID handles the delete action (a=d). The d= key selects what goes;
// with no d= key at all the spec says "delete all images visible on screen",
// i.e. the same as d=a. Case carries meaning: the lowercase variant removes
// only the on-screen placements and keeps the stored image data so the client
// can re-display it with a=p, the uppercase variant frees the data too.
//
// Implemented selectors:
//
//	a/A  every placement on screen (what yazi and other previewers send to
//	     clear a preview: ESC _ G q=2,a=d,d=A ESC \)
//	i/I  the placements of the image named by i=
//
// The remaining selectors (n, c, f, p, q, x, y, z) are ignored rather than
// falling through to delete-by-id, which would drop images the client never
// named.
func (p *parser) kittyDeleteID(id uint32, op string) {
	sel := byte('a') // no d= key means "all visible placements"
	if op != "" {
		sel = op[0]
	}
	freeData := sel >= 'A' && sel <= 'Z'
	sel |= 0x20 // fold to lowercase; only the ASCII letters above matter

	switch sel {
	case 'a':
		p.g.deleteGraphics(0, true)
		// Virtual placements are not "visible on screen" — they own no cells —
		// so the lowercase selector leaves them alone. Only freeing the image
		// data (uppercase) can take them, since without the file there is
		// nothing left to draw.
		if freeData {
			p.g.deleteAllVirtualImages()
			p.kittyDropStore()
		}
	case 'i':
		p.g.deleteGraphics(id, false)
		// d=i names one image explicitly, so its virtual placement goes too:
		// the client asked for that image to stop being displayed, and for a
		// virtual placement the placement *is* the display.
		p.g.deleteVirtualImage(id)
		if freeData {
			if e, ok := p.kittyStore[id]; ok {
				// releaseStoreFile, not a bare os.Remove: encodePNGFile is
				// content-addressed, so another id transmitted the same
				// picture shares this path and must keep it. Delete the
				// entry first or the store counts itself as that user.
				delete(p.kittyStore, id)
				p.releaseStoreFile(e.path)
			}
		}
	}
}

// kittyReply sends a KGP response. quiet: 0=always, 1=suppress OK, 2=always suppress.
func (p *parser) kittyReply(id uint32, quiet int, ok bool) {
	msg := "OK"
	if !ok {
		msg = "EINVAL:unsupported"
	}
	p.kittyReplyMsg(id, quiet, msg)
}

// kittyReplyMsg sends a KGP response carrying msg ("OK" or an error such as
// "ENOENT:..."). quiet: 0=always, 1=suppress OK, 2=always suppress.
//
// A command without an id gets no reply at all. The spec says the terminal
// replies only when the client sent an id, and the client is the only reader
// for one: an anonymous "ESC _ G i=0;OK ESC \" goes to whatever is reading the
// pty — usually the shell, which echoes it into the command line.
func (p *parser) kittyReplyMsg(id uint32, quiet int, msg string) {
	p.kittyReplyKeys(id, quiet, "", msg)
}

// kittyReplyFeatures answers an a=q,e=T query. The reply repeats e=T and each
// supported key from the query whose value is not the default. A client reads a
// missing key as "not supported". The media t=f and t=s are never reported,
// because this terminal does not implement them.
func (p *parser) kittyReplyFeatures(params kgpParams) {
	keys := []byte(",e=T")
	add := func(key string, n int) {
		if n > 0 {
			keys = append(append(keys, ','), key...)
			keys = append(keys, '=')
			keys = strconv.AppendInt(keys, int64(n), 10)
		}
	}
	// f=32 is the default, so only the other two formats are worth naming.
	if params.format == 24 || params.format == 100 {
		add("f", params.format)
	}
	if params.zlib {
		keys = append(keys, ",o=z"...)
	}
	// The decoder refuses a raw image past these limits.
	if params.widthPx <= maxSixelWidth {
		add("s", params.widthPx)
	}
	if params.heightPx <= maxSixelHeight {
		add("v", params.heightPx)
	}
	if !params.colsOver {
		add("c", params.cols)
	}
	if !params.rowsOver {
		add("r", params.rows)
	}
	if params.noCursor {
		add("C", 1)
	}
	if params.virtual {
		add("U", 1)
	}
	p.kittyReplyKeys(params.imageID, params.quiet, string(keys), "OK")
}

// kittyReplyKeys is kittyReplyMsg with extra control keys after the id. keys is
// empty or starts with a comma.
func (p *parser) kittyReplyKeys(id uint32, quiet int, keys, msg string) {
	if p.onReply == nil || id == 0 {
		return
	}
	if quiet == 2 || (quiet == 1 && msg == "OK") {
		return
	}
	buf := make([]byte, 0, 32)
	buf = append(buf, '\x1b', '_', 'G')
	buf = append(buf, 'i', '=')
	buf = strconv.AppendUint(buf, uint64(id), 10)
	buf = append(buf, keys...)
	buf = append(buf, ';')
	buf = append(buf, msg...)
	buf = append(buf, '\x1b', '\\')
	p.onReply(buf)
}

// kittyDecodeImage converts raw bytes into NRGBA based on params.format.
func (p *parser) kittyDecodeImage(params kgpParams, raw []byte) *image.NRGBA {
	if len(raw) == 0 {
		return nil
	}
	switch params.format {
	case 100:
		return decodeImageBytes(raw)
	case 32:
		return kittyRawToNRGBA(raw, params.widthPx, params.heightPx, 4)
	case 24:
		return kittyRawToNRGBA(raw, params.widthPx, params.heightPx, 3)
	default:
		return decodeImageBytes(raw)
	}
}

// kittyInflateLimit is the most bytes an o=z payload may inflate to. A raw
// image needs exactly s*v*bpp bytes, so that is the limit: a few KB of deflate
// data can expand to gigabytes, and this stops at the size the decode can use.
// A PNG (f=100) has no declared size and gets the transmission cap instead.
func kittyInflateLimit(params kgpParams) int {
	bpp := 0
	switch params.format {
	case 32:
		bpp = 4
	case 24:
		bpp = 3
	}
	if bpp == 0 {
		return maxKittyImageBytes
	}
	// Raw dims are bounded by maxSixelWidth/Height at the opening chunk and in
	// kittyRawToNRGBA, so this product fits in an int. A zero or negative dim
	// gives a 0 limit, and the decode refuses the empty result.
	if params.widthPx <= 0 || params.heightPx <= 0 ||
		params.widthPx > maxSixelWidth || params.heightPx > maxSixelHeight {
		return 0
	}
	return params.widthPx * params.heightPx * bpp
}

// kittyInflate decodes zlib data, returning nil when it is corrupt or inflates
// past limit. Past limit is an error and not a truncation: the data does not
// match the image the client described.
func kittyInflate(data []byte, limit int) []byte {
	zr, err := zlib.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil
	}
	// The read result is already captured; a close error is not actionable.
	defer func() { _ = zr.Close() }()
	// Read one byte past limit, so "exactly limit" and "more than limit" can be
	// told apart without inflating the rest.
	out, err := io.ReadAll(io.LimitReader(zr, int64(limit)+1))
	if err != nil || len(out) > limit {
		return nil
	}
	return out
}

// kittyRawToNRGBA constructs image.NRGBA from raw pixel bytes.
func kittyRawToNRGBA(raw []byte, w, h, bpp int) *image.NRGBA {
	if w <= 0 || h <= 0 || bpp < 3 || bpp > 4 {
		return nil
	}
	if w > maxSixelWidth || h > maxSixelHeight {
		return nil
	}
	if len(raw) < w*h*bpp {
		return nil
	}
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := range h {
		for x := range w {
			src := (y*w + x) * bpp
			dst := (y*w + x) * 4
			img.Pix[dst+0] = raw[src+0]
			img.Pix[dst+1] = raw[src+1]
			img.Pix[dst+2] = raw[src+2]
			if bpp == 4 {
				img.Pix[dst+3] = raw[src+3]
			} else {
				img.Pix[dst+3] = 0xFF
			}
		}
	}
	return img
}
