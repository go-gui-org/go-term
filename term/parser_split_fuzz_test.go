package term

// Split invariance: the final state of a terminal session must not depend
// on how the PTY delivers the bytes. This file proves that property with a
// fuzz test.
//
// The two feed paths differ by design (term/parser_feed.go:20-34):
//
//   - parser.Feed is the batch path. It commits a trailing grapheme cluster
//     before it returns, so one call renders all of its input.
//   - parser.feedChunk is the streaming path. It leaves a trailing cluster
//     pending in the grid assembler, so a cluster that straddles a read
//     boundary is completed by the next chunk. It also carries a partial
//     UTF-8 sequence in parser.utf across calls.
//
// The widget drives feedChunk like this (term/widget_loops.go:325-349): a
// read that fills the 4096-byte buffer feeds without a flush, because more
// bytes are already on the way. A short or final read calls parser.Feed, so
// the pending cluster is committed. The fuzz model follows that contract:
// chunks go through feedChunk, and one flush ends the burst. A flush in the
// middle of a cluster would commit it as broken pieces. The reader does that
// only when the child pauses mid-cluster, which the input bytes do not cause.
// TestSplitFlushIntendedDifference pins that documented difference.
//
// Compared state: every field of grid and parser (reflect.DeepEqual on the
// structs, unexported fields included), all parser hook captures (replies,
// titles, clipboard, notifications, downloads, OSC 133 commands), and the
// complete decoded-file inventory of each run's graphics directory.
//
// Seven rewrites make two runs of the same input comparable. Each one is a
// documented exclusion, not a silent skip:
//
//   1. grid.SyncBegan holds a wall-clock stamp. The input bytes do not set
//      it, and two runs cannot share a timestamp. The comparison zeroes it.
//   2. Image paths carry the per-run graphics directory. The file basename
//      is a content hash, so the comparison keeps the basename and compares
//      each run's decoded-file inventory, byte by byte.
//   3. The parser hooks are closures over each run's capture buffers. The
//      comparison nils the hook fields and compares the captures, which are
//      the observable output of those hooks.
//   4. parser.g points at the run's own grid. The comparison nils it and
//      compares the grids directly.
//   5. parser.graphicsDir is the per-run directory for decoded images. The
//      comparison zeroes it; the inventory comparison covers the files.
//   6. parser.utf is a 4-byte scratch array. Only utf[:utfLen] carries a
//      partial rune; the parser never reads past utfLen. The comparison
//      clears the dead tail, so scratch residue from different byte paths
//      cannot read as a state difference. utfLen itself is compared.
//   7. kittyStore eviction picks its victim from Go map iteration order
//      (parser_apc.go evictKittyStore), so at the 256-entry cap two runs
//      of one input can drop different ids. At cap the comparison requires
//      equal sizes and equal entries for the ids both runs kept; the
//      dropped ids may differ. The same holds for the file inventory,
//      because eviction deletes the victim's file. A store below cap
//      proves no eviction ran, so below cap both comparisons stay exact.
//      Eviction followed by an explicit delete can end below cap with the
//      divergence still inside; that takes over 256 complete transmissions
//      plus a delete, which no seed contains and mutation cannot build.

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"
)

// splitRun holds one terminal instance plus every byte that left the parser
// through a hook. The hook captures are part of the compared state.
type splitRun struct {
	g   *grid
	p   *parser
	dir string

	replies  [][]byte
	titles   []string
	clip     [][]byte
	notify   [][2]string
	download [][2]string
	commands []string
}

// newSplitRun builds one terminal wired like the widget wires it: every
// handler installed, clipboard writes allowed, decoded images written under
// dir. Scrollback is on so scroll and reflow state is compared too.
func newSplitRun(dir string) *splitRun {
	r := &splitRun{dir: dir}
	g := newGrid(24, 80)
	g.CellPxW, g.CellPxH = 8, 16
	g.ScrollbackCap = 64
	p := newParser(g)
	p.SetGraphicsDir(dir)
	p.SetReplyHandler(func(b []byte) {
		cp := make([]byte, len(b))
		copy(cp, b)
		r.replies = append(r.replies, cp)
	})
	p.SetTitleHandler(func(s string) { r.titles = append(r.titles, s) })
	p.SetClipboardHandler(func(b []byte) {
		cp := make([]byte, len(b))
		copy(cp, b)
		r.clip = append(r.clip, cp)
	})
	p.SetClipboardWriteAllowed(true)
	p.SetNotifyHandler(func(title, body string) {
		r.notify = append(r.notify, [2]string{title, body})
	})
	p.SetDownloadHandler(func(name string, data []byte) {
		r.download = append(r.download, [2]string{name, string(data)})
	})
	p.SetCommandHandler(func(kind byte, exit int16) {
		r.commands = append(r.commands,
			strconv.Itoa(int(kind))+":"+strconv.Itoa(int(exit)))
	})
	r.g, r.p = g, p
	return r
}

// feedWhole feeds all bytes in one call: the whole-batch path.
func (r *splitRun) feedWhole(data []byte) {
	r.g.Mu.Lock()
	defer r.g.Mu.Unlock()
	r.p.Feed(data)
}

// feedChunks feeds data through feedChunk, one chunk per segment, then
// flushes once. The flush is the end-of-burst event: readLoop calls Feed for
// a short or final read, and Feed flushes. The model feeds the chunks first
// and flushes after the last one, so chunk boundaries are invisible.
func (r *splitRun) feedChunks(data []byte, cuts []int) {
	r.g.Mu.Lock()
	defer r.g.Mu.Unlock()
	prev := 0
	for _, c := range cuts {
		r.p.feedChunk(data[prev:c])
		prev = c
	}
	r.p.feedChunk(data[prev:])
	r.g.FlushGrapheme()
}

// splitRNG is a splitmix64 generator. The fuzz engine mutates the seed
// argument, so one input is tried with many split patterns.
func splitRNG(seed uint64) func() uint64 {
	return func() (x uint64) {
		seed += 0x9e3779b97f4a7c15
		x = seed
		x ^= x >> 30
		x *= 0xbf58476d1ce4e5b9
		x ^= x >> 27
		x *= 0x94d049bb133111eb
		x ^= x >> 31
		return x
	}
}

// randomCuts returns sorted, deduped split positions in 1..len(data)-1.
func randomCuts(data []byte, seed uint64) []int {
	if len(data) < 2 {
		return nil
	}
	next := splitRNG(seed)
	n := 1 + int(next()%16)
	cuts := make([]int, 0, n)
	for range n {
		cuts = append(cuts, 1+int(next()%uint64(len(data)-1)))
	}
	slices.Sort(cuts)
	return slices.Compact(cuts)
}

// dirInventory reads every file in the run's graphics directory, name to
// bytes. Each run owns its directory, so the inventory is exactly what that
// run decoded and left on disk. This includes files no state entry
// references anymore, such as a U=1 transmission without i=: kittyFinish
// writes the PNG, kittyDisplay refuses the id-0 virtual placement, and the
// orphan file stays. Eviction deletes a victim's file, so the inventory
// also proves that both runs deleted the same files.
func dirInventory(t *testing.T, dir string) map[string][]byte {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("ReadDir(%q): %v", dir, err)
	}
	inv := make(map[string][]byte, len(entries))
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatalf("ReadFile(%q): %v", e.Name(), err)
		}
		inv[e.Name()] = data
	}
	return inv
}

// inventoryNames lists an inventory's file names in sorted order, so a
// failure message is deterministic.
func inventoryNames(inv map[string][]byte) []string {
	names := make([]string, 0, len(inv))
	for name := range inv {
		names = append(names, name)
	}
	slices.Sort(names)
	return names
}

// reducedKitty returns a fresh store that holds only the ids present in
// both runs. evictKittyStore picks its victim from map iteration order, so
// at cap two runs of one input keep different ids (exclusion 7). The ids
// both runs kept must still match exactly, so the returned map keeps every
// common entry whole and drops only the victims.
func reducedKitty(a, b map[uint32]kittyEntry) map[uint32]kittyEntry {
	out := make(map[uint32]kittyEntry, len(a))
	for id, e := range a {
		if _, ok := b[id]; ok {
			out[id] = e
		}
	}
	return out
}

// normalizeForCompare rewrites run state in place. The rewrites are the
// documented exclusions in the file comment above. Empty paths stay empty:
// filepath.Base("") returns ".", and a "." entry would break the second
// comparison, which reuses an already-normalized run against a fresh one.
func (r *splitRun) normalizeForCompare() {
	g, p := r.g, r.p
	g.SyncBegan = time.Time{}
	for i := range g.Graphics {
		if g.Graphics[i].Src != "" {
			g.Graphics[i].Src = filepath.Base(g.Graphics[i].Src)
		}
	}
	for i := range g.mainSaved.graphics {
		if g.mainSaved.graphics[i].Src != "" {
			g.mainSaved.graphics[i].Src = filepath.Base(g.mainSaved.graphics[i].Src)
		}
	}
	for k, v := range g.virtualImages {
		if v.Src != "" {
			v.Src = filepath.Base(v.Src)
		}
		g.virtualImages[k] = v
	}
	for k, v := range p.kittyStore {
		if v.path != "" {
			v.path = filepath.Base(v.path)
		}
		p.kittyStore[k] = v
	}
	p.graphicsDir = ""
	clear(p.utf[p.utfLen:]) // scratch tail; see exclusion 6 in the file comment
	p.onTitle = nil
	p.onReply = nil
	p.onClipboard = nil
	p.onNotify = nil
	p.onDownload = nil
	p.onCommand = nil
	p.g = nil
}

// requireSameState compares two runs in full. When they differ, the failure
// names the first differing field and quotes the input bytes.
func requireSameState(t *testing.T, label string, a, b *splitRun, data []byte) {
	t.Helper()
	// Eviction tolerance, exclusion 7: a store at cap means an eviction
	// ran, and the victim choice is map-order nondeterminism. The parser
	// comparison below works on per-call copies, so reducing a copy cannot
	// leak into the next comparison that reuses this run. Unequal sizes
	// never take this path, so a size difference still fails exactly.
	atCap := len(a.p.kittyStore) == maxKittyStoreEntries &&
		len(b.p.kittyStore) == maxKittyStoreEntries
	a.normalizeForCompare()
	b.normalizeForCompare()
	pa, pb := *a.p, *b.p
	if atCap {
		pa.kittyStore = reducedKitty(a.p.kittyStore, b.p.kittyStore)
		pb.kittyStore = reducedKitty(b.p.kittyStore, a.p.kittyStore)
	}

	if !reflect.DeepEqual(a.g, b.g) {
		path, desc := walkDiff("grid", reflect.ValueOf(a.g), reflect.ValueOf(b.g))
		t.Fatalf("split changed the grid state (%s).\n"+
			"first difference: %s\n%s\ninput: %q",
			label, desc, path, data)
	}
	if !reflect.DeepEqual(pa, pb) {
		path, desc := walkDiff("parser", reflect.ValueOf(&pa), reflect.ValueOf(&pb))
		t.Fatalf("split changed the parser state (%s).\n"+
			"first difference: %s\n%s\ninput: %q",
			label, desc, path, data)
	}
	if !reflect.DeepEqual(a.replies, b.replies) {
		t.Fatalf("replies differ (%s).\nwhole: %q\nsplit: %q\ninput: %q",
			label, a.replies, b.replies, data)
	}
	if !reflect.DeepEqual(a.titles, b.titles) {
		t.Fatalf("titles differ (%s).\nwhole: %q\nsplit: %q\ninput: %q",
			label, a.titles, b.titles, data)
	}
	if !reflect.DeepEqual(a.clip, b.clip) {
		t.Fatalf("clipboard writes differ (%s).\nwhole: %q\nsplit: %q\ninput: %q",
			label, a.clip, b.clip, data)
	}
	if !reflect.DeepEqual(a.notify, b.notify) {
		t.Fatalf("notifications differ (%s).\nwhole: %q\nsplit: %q\ninput: %q",
			label, a.notify, b.notify, data)
	}
	if !reflect.DeepEqual(a.download, b.download) {
		t.Fatalf("downloads differ (%s).\nwhole: %q\nsplit: %q\ninput: %q",
			label, a.download, b.download, data)
	}
	if !reflect.DeepEqual(a.commands, b.commands) {
		t.Fatalf("OSC 133 commands differ (%s).\nwhole: %q\nsplit: %q\ninput: %q",
			label, a.commands, b.commands, data)
	}
	invA, invB := dirInventory(t, a.dir), dirInventory(t, b.dir)
	if atCap {
		// Eviction may have deleted a different victim's file in each
		// run, so a name present in only one directory is expected.
		// Files both runs kept must still be identical.
		for name, contents := range invA {
			if other, ok := invB[name]; ok && !bytes.Equal(contents, other) {
				t.Fatalf("decoded file %q differs (%s): %d vs %d bytes\n"+
					"input: %q", name, label, len(contents), len(other), data)
			}
		}
		return
	}
	if len(invA) != len(invB) {
		t.Fatalf("decoded-file count differs (%s): %d vs %d\n"+
			"whole: %q\nsplit: %q\ninput: %q",
			label, len(invA), len(invB),
			inventoryNames(invA), inventoryNames(invB), data)
	}
	for name, fileA := range invA {
		fileB, ok := invB[name]
		if !ok {
			t.Fatalf("decoded file %q exists only in the whole run (%s)\n"+
				"whole: %q\nsplit: %q\ninput: %q",
				name, label, inventoryNames(invA), inventoryNames(invB), data)
		}
		if !bytes.Equal(fileA, fileB) {
			t.Fatalf("decoded file %q differs (%s): %d vs %d bytes\ninput: %q",
				name, label, len(fileA), len(fileB), data)
		}
	}
}

// walkDiff walks a and b in parallel and returns the path of the first
// differing value, or empty strings when none is found. It runs only after
// reflect.DeepEqual reported a difference, so it is a diagnostic, not the
// comparison. Func fields are skipped: normalizeForCompare already nils them.
func walkDiff(path string, a, b reflect.Value) (string, string) {
	if !a.IsValid() || !b.IsValid() {
		if a.IsValid() != b.IsValid() {
			return path, fmt.Sprintf("valid: %v vs %v", a.IsValid(), b.IsValid())
		}
		return "", ""
	}
	if a.Type() != b.Type() {
		return path, fmt.Sprintf("types %s vs %s", a.Type(), b.Type())
	}
	switch a.Kind() {
	case reflect.Func:
		return "", ""
	case reflect.Pointer, reflect.Interface:
		switch {
		case a.IsNil() && b.IsNil():
			return "", ""
		case a.IsNil() != b.IsNil():
			return path, fmt.Sprintf("nil: %v vs %v", !a.IsNil(), !b.IsNil())
		}
		return walkDiff(path, a.Elem(), b.Elem())
	case reflect.Struct:
		for i := range a.NumField() {
			field := a.Type().Field(i)
			if field.Type.Kind() == reflect.Func {
				continue
			}
			if p, d := walkDiff(path+"."+field.Name, a.Field(i), b.Field(i)); p != "" {
				return p, d
			}
		}
	case reflect.Slice, reflect.Array:
		if a.Len() != b.Len() {
			return path, fmt.Sprintf("len %d vs %d", a.Len(), b.Len())
		}
		for i := range a.Len() {
			if p, d := walkDiff(fmt.Sprintf("%s[%d]", path, i),
				a.Index(i), b.Index(i)); p != "" {
				return p, d
			}
		}
	case reflect.Map:
		if a.Len() != b.Len() {
			return path, fmt.Sprintf("len %d vs %d", a.Len(), b.Len())
		}
		iter := a.MapRange()
		for iter.Next() {
			k := iter.Key()
			bv := b.MapIndex(k)
			if !bv.IsValid() {
				return path + "[" + keyDisplay(k) + "]", "key missing in b"
			}
			if p, d := walkDiff(path+"["+keyDisplay(k)+"]",
				iter.Value(), bv); p != "" {
				return p, d
			}
		}
	case reflect.String:
		if a.String() != b.String() {
			return path, fmt.Sprintf("%q vs %q", a.String(), b.String())
		}
	case reflect.Bool:
		if a.Bool() != b.Bool() {
			return path, fmt.Sprintf("%v vs %v", a.Bool(), b.Bool())
		}
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		if a.Int() != b.Int() {
			return path, fmt.Sprintf("%d vs %d", a.Int(), b.Int())
		}
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		if a.Uint() != b.Uint() {
			return path, fmt.Sprintf("%d vs %d", a.Uint(), b.Uint())
		}
	case reflect.Float32, reflect.Float64:
		if a.Float() != b.Float() {
			return path, fmt.Sprintf("%v vs %v", a.Float(), b.Float())
		}
	}
	return "", ""
}

// keyDisplay renders a map key for a failure message.
func keyDisplay(k reflect.Value) string {
	switch k.Kind() {
	case reflect.String:
		return strconv.Quote(k.String())
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		return strconv.FormatInt(k.Int(), 10)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		return strconv.FormatUint(k.Uint(), 10)
	}
	return "?"
}

// png1x1Base64 is a valid 1x1 RGBA PNG. The kitty chunked seed splits its
// base64 text across a continuation boundary.
const png1x1Base64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAYAAAAfFcSJ" +
	"AAAADUlEQVR42mNkYPhfDwAChwGA60e6kgAAAABJRU5ErkJggg=="

func FuzzSplitInvariance(f *testing.F) {
	png := png1x1Base64
	mid := len(png) / 2
	// 256 store-only transmissions fill the off-screen cache; the 257th
	// evicts, so this seed exercises the eviction tolerance (exclusion 7)
	// on every seed run.
	var capSeed bytes.Buffer
	for id := 1; id <= maxKittyStoreEntries+1; id++ {
		fmt.Fprintf(&capSeed, "\x1b_Ga=t,f=100,i=%d,q=1;%s\x1b\\", id, png)
	}
	// A U=1 transmission without i=: kittyFinish writes the PNG,
	// kittyDisplay refuses the id-0 virtual placement, and the orphan
	// file stays on disk for the inventory comparison to catch.
	orphanSeed := "\x1b_Ga=T,U=1,f=100,q=1;" + png + "\x1b\\"
	seeds := append([][]byte{
		[]byte("hello\r\nworld"),
		[]byte("\x1b[31mred\x1b[0m plain"),
		[]byte("\x1b[2J\x1b[H\x1b[1;38;2;10;20;30mtrue\x1b[0m"),
		[]byte("e\xcc\x81combining"),                   // e plus combining acute
		[]byte("\U0001F468\u200D\U0001F469"),           // man ZWJ woman: one cluster
		[]byte("\U0001F1FA\U0001F1F8flag"),             // regional-indicator pair
		[]byte("\u0930\u094D\u092F\u093E"),             // Brahmic conjunct
		[]byte("\x1b[6n\x1b[c\x1b[?6n\x1b[5n"),         // reports that emit replies
		[]byte("\x1b[?2026h\x1bP=1s\x1b\\\x1b[?2026l"), // synchronized updates
		[]byte("\x1b]0;title\x07\x1b]4;1;rgb:ff/00/00\x07" +
			"\x1b]8;;https://go-gui.com\x07link\x1b]8;;\x07"),
		[]byte("\x1b]52;c;dGVzdA==\x07"), // clipboard write
		[]byte("\x1b]133;A\x07$ \x1b]133;B\x07ls" +
			"\x1b]133;C\x07out\x1b]133;D;0\x07"),
		[]byte("\x1b[?69h\x1b[10;30s\x1b[5;20r margins"),
		[]byte("\x1b[?40h\x1b[?3hcolumnmode\x1b[?3l"),
		[]byte("\x1b[>5u\x1b[=5;2u\x1b[<u\x1b[?u"), // kitty keyboard
		[]byte("\x1bP0;0;0q#0~\x1b\\"),             // sixel single-pixel frame
		[]byte("\x1b_Ga=T,f=100,i=11,m=1,q=1;" + png[:mid] + "\x1b\\" +
			"\x1b_Gm=0,q=1;" + png[mid:] + "\x1b\\"), // kitty chunked image
		[]byte("\x1b_Ga=T,f=24,s=4,v=1,q=2;aGVsbG8=\x1b\\"), // kitty raw RGB
		capSeed.Bytes(),    // 257 store-only images: eviction at cap
		[]byte(orphanSeed), // decoded file no state entry references
		[]byte("\x1b]1337;File=name=AAABAAAA;size=5;inline=0:aGVsbG8=\x07"),
		[]byte("\x1b]9;4;1;50\x07progress"),
		[]byte("\x1bcreset\x1b[!p"),
		[]byte("x\x1b[10brep"),
		[]byte("\x1b[5;10r" + strings.Repeat("\r\n", 40) + "scrolled"),
		[]byte("\x1b[?1049h alt \x1b[?1049l main"),
		[]byte("\x1b[1\x1b[2mspliced"),  // ESC restarts inside a CSI
		[]byte("\x1b[31;\x18cancelled"), // CAN inside a CSI
		{},
	}, fixtureSeeds(f)...)
	for _, s := range seeds {
		f.Add(s, uint64(1))
		f.Add(s, uint64(0xdeadbeef))
	}
	f.Fuzz(func(t *testing.T, data []byte, splitSeed uint64) {
		base := t.TempDir()
		wholeDir := filepath.Join(base, "whole")
		bytesDir := filepath.Join(base, "bytes")
		cutsDir := filepath.Join(base, "cuts")
		for _, d := range []string{wholeDir, bytesDir, cutsDir} {
			if err := os.MkdirAll(d, 0o755); err != nil {
				t.Fatalf("MkdirAll: %v", err)
			}
		}

		// Strategy 1: all bytes in one Feed call.
		whole := newSplitRun(wholeDir)
		whole.feedWhole(data)

		// Strategy 2: one byte per chunk, the finest possible split.
		each := newSplitRun(bytesDir)
		cuts := make([]int, 0, max(len(data)-1, 0))
		for i := 1; i < len(data); i++ {
			cuts = append(cuts, i)
		}
		each.feedChunks(data, cuts)

		// Strategy 3: random split points, driven by the fuzz seed.
		random := newSplitRun(cutsDir)
		random.feedChunks(data, randomCuts(data, splitSeed))

		requireSameState(t, "whole vs byte-at-a-time", whole, each, data)
		requireSameState(t, "whole vs random chunks", whole, random, data)
	})
}

// TestSplitFlushIntendedDifference pins the one intended difference between
// the whole-batch path and a caller that flushes mid-cluster. Feed flushes a
// trailing cluster before it returns. A flush between the two halves of a
// ZWJ emoji commits the base emoji alone, and the second half can no longer
// join it. readLoop produces this only when the child pauses inside a
// cluster; the byte content alone never does. If this test fails, the
// documented behavior changed, and the fuzz model above needs a review.
func TestSplitFlushIntendedDifference(t *testing.T) {
	const family = "\U0001F468\u200D\U0001F469" // man ZWJ woman

	whole := newSplitRun(t.TempDir())
	whole.feedWhole([]byte(family))

	split := newSplitRun(t.TempDir())
	split.g.Mu.Lock()
	split.p.feedChunk([]byte("\U0001F468"))
	split.g.FlushGrapheme()
	split.p.feedChunk([]byte("\u200D\U0001F469"))
	split.g.FlushGrapheme()
	split.g.Mu.Unlock()

	if whole.g.CursorC != 2 {
		t.Fatalf("whole run cursor = %d, want 2 (one width-2 cluster)",
			whole.g.CursorC)
	}
	if !slices.Contains(whole.g.clusters, family) {
		t.Fatalf("whole run did not intern the full cluster; pool = %q",
			whole.g.clusters)
	}
	if split.g.CursorC == whole.g.CursorC {
		t.Fatalf("the documented difference is gone: both runs end at "+
			"cursor %d. Update this file's model notes.", whole.g.CursorC)
	}
}
