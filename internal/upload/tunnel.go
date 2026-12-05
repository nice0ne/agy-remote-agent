package upload

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os/exec"
	"regexp"
	"strings"
)

var tryCloudflareURLRe = regexp.MustCompile(`https://[a-zA-Z0-9-]+\.trycloudflare\.com`)

// ParseCloudflaredURL extracts a quick-tunnel trycloudflare.com URL from a cloudflared log line.
func ParseCloudflaredURL(line string) (string, bool) {
	match := tryCloudflareURLRe.FindString(line)
	if match == "" {
		return "", false
	}
	return match, true
}

// StartCloudflared launches a Cloudflare quick tunnel pointing at listenAddr and invokes onURL
// as soon as the generated trycloudflare.com URL is emitted. It blocks until ctx is cancelled or the process exits.
func StartCloudflared(ctx context.Context, binPath, listenAddr string, onURL func(string)) error {
	if strings.TrimSpace(binPath) == "" {
		binPath = "cloudflared"
	}
	target := strings.TrimSpace(listenAddr)
	if strings.HasPrefix(target, ":") {
		target = "127.0.0.1" + target
	}
	if !strings.HasPrefix(target, "http://") && !strings.HasPrefix(target, "https://") {
		target = "http://" + target
	}

	cmd := exec.CommandContext(ctx, binPath, "tunnel", "--no-autoupdate", "--url", target)
	pr, pw := io.Pipe()
	cmd.Stdout = pw
	cmd.Stderr = pw

	if err := cmd.Start(); err != nil {
		_ = pw.Close()
		_ = pr.Close()
		return fmt.Errorf("start cloudflared (%s): %w", binPath, err)
	}

	doneScan := make(chan struct{})
	go func() {
		defer close(doneScan)
		scanner := bufio.NewScanner(pr)
		sent := false
		for scanner.Scan() {
			if sent {
				continue
			}
			if u, ok := ParseCloudflaredURL(scanner.Text()); ok {
				sent = true
				if onURL != nil {
					onURL(u)
				}
			}
		}
	}()

	err := cmd.Wait()
	_ = pw.Close()
	<-doneScan
	_ = pr.Close()
	if ctx.Err() != nil {
		return nil
	}
	return err
}
