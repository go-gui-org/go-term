package workspace

import "testing"

func TestSetGeneral_SmoothScroll(t *testing.T) {
	for val, want := range map[string]bool{"on": true, "off": false, "true": true} {
		var c workspaceConfig
		if err := c.setGeneral("smooth-scroll", val); err != nil {
			t.Fatalf("%q: %v", val, err)
		}
		if !c.hasSmoothScroll || c.smoothScroll != want {
			t.Errorf("%q: got %v (set=%v)", val, c.smoothScroll, c.hasSmoothScroll)
		}
	}
	var c workspaceConfig
	if err := c.setGeneral("smooth-scroll", "maybe"); err == nil || c.hasSmoothScroll {
		t.Errorf("maybe: err=%v set=%v", err, c.hasSmoothScroll)
	}
}

// Default on, explicit off, and a reload in both directions.
func TestReloadConfig_SmoothScroll(t *testing.T) {
	ws, path := newConfiguredWorkspace(t, "")
	if ws.cfg.opts.noSmoothScroll {
		t.Fatal("smooth scroll must default to on")
	}
	writeConfig(t, path, "[general]\nsmooth-scroll = off\n")
	ws.reloadConfig()
	if !ws.cfg.opts.noSmoothScroll {
		t.Error("smooth-scroll = off not applied")
	}
	writeConfig(t, path, "")
	ws.reloadConfig()
	if ws.cfg.opts.noSmoothScroll {
		t.Error("removed key did not revert to on")
	}
}
