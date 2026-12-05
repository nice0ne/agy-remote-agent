package upload

import "testing"

func TestParseCloudflaredURL(t *testing.T) {
	lines := []struct {
		line string
		want string
		ok   bool
	}{
		{
			line: "2026-12-05T13:00:00Z INF |  https://random-words-here.trycloudflare.com  |",
			want: "https://random-words-here.trycloudflare.com",
			ok:   true,
		},
		{
			line: "2026-12-05T13:00:00Z INF Requesting new quick Tunnel on trycloudflare.com...",
			want: "",
			ok:   false,
		},
		{
			line: "https://sub123.trycloudflare.com/extra",
			want: "https://sub123.trycloudflare.com",
			ok:   true,
		},
	}

	for _, tc := range lines {
		got, ok := ParseCloudflaredURL(tc.line)
		if ok != tc.ok || got != tc.want {
			t.Fatalf("ParseCloudflaredURL(%q) = (%q, %v), want (%q, %v)", tc.line, got, ok, tc.want, tc.ok)
		}
	}
}
