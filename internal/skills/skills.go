package skills

import (
	"errors"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

type Skill struct {
	Name        string
	Description string
	Scope       string // "global" or "workspace"
	Path        string
}

type frontmatter struct {
	Name        string `yaml:"name"`
	Description string `yaml:"description"`
}

// ListAll returns installed global skills (~/.gemini/config/skills) and workspace skills (<workspace>/.gemini/skills).
func ListAll(workspacePath string) ([]Skill, error) {
	var all []Skill

	if home, err := os.UserHomeDir(); err == nil && home != "" {
		globalDir := filepath.Join(home, ".gemini", "config", "skills")
		items, err := ListFromDir(globalDir, "global")
		if err != nil {
			return nil, err
		}
		all = append(all, items...)
	}

	if strings.TrimSpace(workspacePath) != "" {
		wsDir := filepath.Join(workspacePath, ".gemini", "skills")
		items, err := ListFromDir(wsDir, "workspace")
		if err != nil {
			return nil, err
		}
		all = append(all, items...)
	}

	sort.Slice(all, func(i, j int) bool {
		if all[i].Scope != all[j].Scope {
			return all[i].Scope < all[j].Scope
		}
		return all[i].Name < all[j].Name
	})
	return all, nil
}

// ListFromDir scans immediate subdirectories of dir for SKILL.md files.
func ListFromDir(dir, scope string) ([]Skill, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}

	var out []Skill
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		skillFile := filepath.Join(dir, entry.Name(), "SKILL.md")
		data, err := os.ReadFile(skillFile)
		if err != nil {
			continue
		}
		fm := parseFrontmatter(string(data))
		name := strings.TrimSpace(fm.Name)
		if name == "" {
			name = entry.Name()
		}
		out = append(out, Skill{
			Name:        name,
			Description: strings.TrimSpace(fm.Description),
			Scope:       scope,
			Path:        skillFile,
		})
	}
	return out, nil
}

func parseFrontmatter(content string) frontmatter {
	normalized := strings.ReplaceAll(content, "\r\n", "\n")
	if !strings.HasPrefix(normalized, "---\n") {
		return frontmatter{}
	}
	rest := normalized[len("---\n"):]
	endIdx := strings.Index(rest, "\n---")
	if endIdx < 0 {
		return frontmatter{}
	}
	var fm frontmatter
	_ = yaml.Unmarshal([]byte(rest[:endIdx]), &fm)
	return fm
}
