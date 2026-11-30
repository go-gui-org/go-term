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
		{Label: "Resize panes", Keys: "Drag divider"},
		{Label: "Reorder tabs", Keys: "Drag tab"},
	}
	if ws.cfg.opts.middleClickPaste {
		rows = append(rows, term.ShortcutInfo{Label: "Paste", Keys: "Middle click"})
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
