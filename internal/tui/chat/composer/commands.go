package composer

import (
	"slices"
	"strings"

	"github.com/sahilm/fuzzy"
)

// SlashEntryKind distinguishes fixed built-ins from dynamically discovered
// user-invocable skills.
type SlashEntryKind int

const (
	SlashEntryBuiltIn SlashEntryKind = iota
	SlashEntrySkill
)

// Command represents a slash completion/resolution entry.
type Command struct {
	Name         string
	Aliases      []string
	Description  string
	Usage        string
	Subcommands  []Subcommand // Optional subcommands
	Kind         SlashEntryKind
	ArgumentHint string
	Source       string
}

// Subcommand represents a subcommand of a slash command
type Subcommand struct {
	Name        string
	Description string
}

// commandSource implements fuzzy.Source for command searching
type commandSource []Command

func (c commandSource) String(i int) string {
	return c[i].Name
}

func (c commandSource) Len() int {
	return len(c)
}

// FilterCommandEntries filters a supplied static/dynamic slash catalog. If query
// contains a space (for example, "mcp "), it returns subcommands for the parent.
func FilterCommandEntries(commands []Command, query string) []Command {
	if query == "" {
		return commands
	}

	// Remove leading slash if present
	query = strings.TrimPrefix(query, "/")

	// Check for subcommand completion (query contains space)
	if idx := strings.Index(query, " "); idx != -1 {
		cmdName := strings.ToLower(query[:idx])
		subQuery := strings.ToLower(strings.TrimSpace(query[idx+1:]))

		// Find the parent command
		for _, cmd := range commands {
			if cmd.Name == cmdName || slices.Contains(cmd.Aliases, cmdName) {
				if len(cmd.Subcommands) == 0 {
					return nil // No subcommands for this command
				}
				// Return subcommands as pseudo-commands
				var result []Command
				for _, sub := range cmd.Subcommands {
					// Filter by subquery if present
					if subQuery == "" || strings.HasPrefix(sub.Name, subQuery) {
						result = append(result, Command{
							Name:        cmd.Name + " " + sub.Name,
							Description: sub.Description,
						})
					}
				}
				return result
			}
		}
		return nil
	}

	// Exact command names are definitive. Aliases are not: a short alias may
	// also be a useful prefix for another command (for example, /sh should show
	// both /shell and /share).
	queryLower := strings.ToLower(query)
	if len(query) > 1 {
		for _, cmd := range commands {
			if cmd.Name == queryLower {
				return []Command{cmd}
			}
		}
	}

	var result []Command
	seen := make(map[string]bool)
	appendCommand := func(cmd Command) {
		if !seen[cmd.Name] {
			seen[cmd.Name] = true
			result = append(result, cmd)
		}
	}

	// Put direct name-prefix matches first, followed by exact aliases and fuzzy
	// matches. This keeps likely completions visible without an alias hiding a
	// longer command.
	for _, cmd := range commands {
		if strings.HasPrefix(cmd.Name, queryLower) {
			appendCommand(cmd)
		}
	}
	if len(query) > 1 {
		for _, cmd := range commands {
			if slices.Contains(cmd.Aliases, queryLower) {
				appendCommand(cmd)
			}
		}
	}

	source := commandSource(commands)
	for _, match := range fuzzy.FindFrom(query, source) {
		appendCommand(commands[match.Index])
	}

	return result
}
