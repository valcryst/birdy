package birdc

import (
	"context"
	"strings"
	"testing"
	"time"
)

// The replies BIRD 2.17.5 sends to "disable cf" and "enable cf", including the
// informational line it uses when the protocol already is in that state.
func TestSetProtocolEnabled(t *testing.T) {
	for _, tc := range []struct {
		name    string
		enabled bool
		reply   string
		command string
		changed bool
	}{
		{"disable", false, "0009-cf: disabled\n0000 \n", "disable cf", true},
		{"disable an already disabled protocol", false, "0008-cf: already disabled\n0000 \n", "disable cf", false},
		{"enable", true, "0011-cf: enabled\n0000 \n", "enable cf", true},
		{"enable an already enabled protocol", true, "0010-cf: already enabled\n0000 \n", "enable cf", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path, sent := scriptedBird(t, map[string]string{tc.command: tc.reply})
			c, err := Dial(path, 5*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			changed, err := c.SetProtocolEnabled(context.Background(), "cf", tc.enabled)
			if err != nil {
				t.Fatalf("SetProtocolEnabled: %v", err)
			}
			if changed != tc.changed {
				t.Errorf("changed = %v, want %v", changed, tc.changed)
			}
			if cmd := <-sent; cmd != tc.command {
				t.Errorf("sent %q, want %q", cmd, tc.command)
			}
		})
	}
}

// A reply that names no outcome must be an error: reporting success would claim a
// switch BIRD never confirmed.
func TestSetProtocolEnabledRefusesAnUnreadableAnswer(t *testing.T) {
	path, _ := scriptedBird(t, map[string]string{"disable cf": "0000 nothing happened\n"})
	c, err := Dial(path, 5*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	_, err = c.SetProtocolEnabled(context.Background(), "cf", false)
	if err == nil || !strings.Contains(err.Error(), "nothing happened") {
		t.Fatalf("err = %v, want one carrying BIRD's answer", err)
	}
}
