package history

import (
	"context"
	"fmt"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
)

type Conversation struct {
	ID       string
	Size     string
	Modified string
	Status   string
	Title    string
}

type Lister interface {
	List(ctx context.Context, limit int) ([]Conversation, error)
}

type CLILister struct {
	AgyPath string
}

var convLineRe = regexp.MustCompile(`^([0-9a-fA-F-]{36})\s+(\S+\s+\S+)\s+(\d{4}-\d{2}-\d{2}\s+\d{2}:\d{2})\s+(\S+)\s+(.+)$`)

func (l *CLILister) List(ctx context.Context, limit int) ([]Conversation, error) {
	if limit <= 0 {
		limit = 10
	}
	cmd := exec.CommandContext(ctx, l.AgyPath, "conversations", "list", "--limit", strconv.Itoa(limit), "--sort", "age")
	out, err := cmd.CombinedOutput()
	if err != nil {
		return nil, fmt.Errorf("agy conversations list: %w (%s)", err, strings.TrimSpace(string(out)))
	}
	return ParseConversationsOutput(string(out)), nil
}

func ParseConversationsOutput(output string) []Conversation {
	lines := strings.Split(strings.ReplaceAll(output, "\r\n", "\n"), "\n")
	var result []Conversation
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		m := convLineRe.FindStringSubmatch(trimmed)
		if m == nil {
			continue
		}
		result = append(result, Conversation{
			ID:       m[1],
			Size:     strings.TrimSpace(m[2]),
			Modified: strings.TrimSpace(m[3]),
			Status:   strings.TrimSpace(m[4]),
			Title:    strings.TrimSpace(m[5]),
		})
	}
	return result
}
