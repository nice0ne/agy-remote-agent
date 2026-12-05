package telegram

import (
	"strings"
	"testing"
)

func TestFormatTelegramHTMLBasicAndCode(t *testing.T) {
	in := "# Debug Summary\n\nCheck **status** and `x < y & z`.\n\n```go\nfmt.Println(\"a < b\")\n```"
	got := FormatTelegramHTML(in)

	if !strings.Contains(got, "<b>Debug Summary</b>") {
		t.Fatalf("missing heading bold: %q", got)
	}
	if !strings.Contains(got, "<b>status</b>") {
		t.Fatalf("missing bold: %q", got)
	}
	if !strings.Contains(got, "<code>x &lt; y &amp; z</code>") {
		t.Fatalf("missing escaped inline code: %q", got)
	}
	if !strings.Contains(got, `<pre><code class="language-go">fmt.Println(&#34;a &lt; b&#34;)</code></pre>`) {
		t.Fatalf("missing code block: %q", got)
	}
}

func TestFormatTelegramHTMLTable(t *testing.T) {
	in := "| Service | Status | Port |\n|---|---|---|\n| upload | OK | 8080 |\n| tunnel | Ready | 443 |"
	got := FormatTelegramHTML(in)

	if !strings.HasPrefix(got, "<pre>") || !strings.HasSuffix(got, "</pre>") {
		t.Fatalf("expected <pre> wrapped table, got %q", got)
	}
	if !strings.Contains(got, "Service | Status | Port") {
		t.Fatalf("expected aligned header, got %q", got)
	}
	if !strings.Contains(got, "--------+--------+-----") {
		t.Fatalf("expected separator line, got %q", got)
	}
	if !strings.Contains(got, "upload  | OK     | 8080") {
		t.Fatalf("expected aligned row, got %q", got)
	}
}

func TestFormatTelegramHTMLUnclosedFenceDuringStream(t *testing.T) {
	in := "Running:\n```bash\ngo test ./..."
	got := FormatTelegramHTML(in)
	if !strings.HasSuffix(got, "</code></pre>") {
		t.Fatalf("expected auto-closed code fence for streaming, got %q", got)
	}
}
