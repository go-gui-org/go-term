package workspace

import (
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/go-gui-org/go-term/term"
)

// The sections below carry what the binding table cannot: pointer gestures,
// keys that only work inside an overlay, commands with no chord, and a few
// live facts about the running session. Workspace and Terminal are generated
// from the live tables; these are assembled here so help.go stays the layout.

// helpMouseRows lists the fixed pointer gestures. They are not rebindable and
// not in any table, so this list is hand-kept — docs/config.md ("Selection and
// mouse") is the reference it must agree with, and TestHelpMouseRows pins the
// set so a rename or removal here is deliberate.
//
// Middle-click paste is a config option that defaults off on macOS and
// Windows, so its row appears only when the option is on: a line for a gesture
// that does nothing would send the reader hunting for a bug.
func (ws *Workspace) helpMouseRows() []term.ShortcutInfo {
	rows := []term.ShortcutInfo{
		{Label: "Select text (copies on release)", Keys: "Drag"},
		{Label: "Select word, URL or path", Keys: "Double click"},
		{Label: "Select line", Keys: "Triple click"},
		{Label: "Select a rectangle", Keys: "Alt+drag"},
		{Label: "Extend selection", Keys: "Shift+click"},
		// Cmd and Ctrl both open a link (widget_mouse.go onMouseUp).
		{Label: "Open link", Keys: "Cmd/Ctrl+click"},
	}
	if ws.cfg.opts.middleClickPaste {
		rows = append(rows, term.ShortcutInfo{Label: "Paste", Keys: "Middle click"})
	}
	return rows
}

// commandKeys returns the chord of the command with the given ID, or "" when
// it is unknown or unbound. Reading the live table means a rebound key shows
// its real chord, the same rule the footer follows for the toggle.
func (ws *Workspace) commandKeys(id string) string {
	for _, cmd := range ws.commands {
		if cmd.ID == id && cmd.Shortcut.IsSet() {
			return cmd.Shortcut.String()
		}
	}
	return ""
}

// helpOverlayRows lists the keys that act only while the command palette or
// theme browser is open (or the search bar, for Esc). The list keys come from
// the command table so a rebinding shows; a row whose key is unbound is
// dropped rather than shown blank.
func (ws *Workspace) helpOverlayRows() []term.ShortcutInfo {
	var rows []term.ShortcutInfo
	add := func(label string, ids ...string) {
		keys := make([]string, 0, len(ids))
		for _, id := range ids {
			if k := ws.commandKeys(id); k != "" {
				keys = append(keys, k)
			}
		}
		if len(keys) > 0 {
			rows = append(rows, term.ShortcutInfo{Label: label, Keys: strings.Join(keys, " / ")})
		}
	}
	add("Move selection", "workspace.overlayUp", "workspace.overlayDown")
	add("Page through list", "workspace.overlayPageUp", "workspace.overlayPageDown")
	add("Choose", "workspace.overlayConfirm")
	add("Close palette, themes, help", "workspace.dismissOverlay")
	// Esc in the search bar is text editing inside term, not a binding, so it
	// has no table to read from.
	rows = append(rows, term.ShortcutInfo{Label: "Close search bar", Keys: "Esc"})
	return rows
}

// helpPaletteOnlyRows lists the labeled commands that have no chord, so a
// reader learns they exist. Embedder commands ride the same table and show up
// here too. Keys is empty on purpose: the row is "reachable by name only".
func (ws *Workspace) helpPaletteOnlyRows() []term.ShortcutInfo {
	var rows []term.ShortcutInfo
	for _, cmd := range ws.commands {
		if cmd.Label == "" || cmd.Shortcut.IsSet() {
			continue
		}
		rows = append(rows, term.ShortcutInfo{Label: cmd.Label})
	}
	return rows
}

// helpSessionRows reports live state: what a bug report needs, and the
// pointer to the config file a reader wants after seeing a chord they dislike.
func (ws *Workspace) helpSessionRows() []term.ShortcutInfo {
	themeName := ws.cfg.opts.themeName
	if themeName == "" {
		themeName = "default"
	}
	rows := []term.ShortcutInfo{{Label: "Theme", Keys: themeName}}

	if p := ws.ActivePane(); p != nil {
		rows = append(rows,
			term.ShortcutInfo{Label: "Font size", Keys: fmtFontSize(p.FontSize())},
			term.ShortcutInfo{Label: "Shell PID", Keys: strconv.Itoa(p.PID())},
		)
	}

	bc := "off"
	if tab := ws.activeTabPtr(); tab != nil && tab.broadcast {
		bc = "on"
	}
	rows = append(rows, term.ShortcutInfo{Label: "Broadcast input", Keys: bc})

	path := ws.cfg.ConfigPath
	if path == "" {
		path = DefaultConfigPath()
	}
	rows = append(rows,
		term.ShortcutInfo{Label: "Config file", Keys: tildePath(path)},
		term.ShortcutInfo{Label: "Rebind keys in", Keys: "[keybindings]"},
	)
	return rows
}

// fmtFontSize prints a size without a trailing ".0": 13 not 13.0, 13.5 kept.
func fmtFontSize(s float32) string {
	return fmt.Sprintf("%g pt", s)
}

// tildePath shortens a path under the home directory to "~/…" so a long
// config path fits the column. Any other path is returned unchanged.
func tildePath(p string) string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	rel, err := filepath.Rel(home, p)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return p
	}
	return filepath.Join("~", rel)
}
