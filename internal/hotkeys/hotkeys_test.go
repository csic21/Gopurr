package hotkeys

import "testing"

func TestParseKey(t *testing.T) {
	cases := []struct {
		key       string
		keycode   uint32
		modifiers uint32
	}{
		{"Super+Shift+P", 35, 256 | 512},
		{"Ctrl+Alt+P", 35, 4096 | 2048},
		{"Super+Space", 49, 256},
		{"Ctrl+Alt+F5", 96, 4096 | 2048},
		{"Super+1", 18, 256},
	}
	for _, c := range cases {
		code, mods, err := parseKey(c.key)
		if err != nil {
			t.Fatalf("%s: %v", c.key, err)
		}
		if code != c.keycode || mods != c.modifiers {
			t.Fatalf("%s = (%d,%d), want (%d,%d)", c.key, code, mods, c.keycode, c.modifiers)
		}
	}
	for _, bad := range []string{"P", "Super+Enter", "Hyper+P"} {
		if _, _, err := parseKey(bad); err == nil {
			t.Fatalf("%q accepted", bad)
		}
	}
}

func TestDispatchInvokesCallbackByID(t *testing.T) {
	b := &backend{byID: map[uint32]*registration{}, byKey: map[string]*registration{}}
	called := false
	b.byID[7] = &registration{id: 7, fn: func() { called = true }}
	b.dispatch(7)
	if !called {
		t.Fatal("dispatch did not invoke the registered callback")
	}
	b.dispatch(404) // unknown id is a no-op
}
