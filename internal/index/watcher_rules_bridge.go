//go:build bridge_only

package index

import "github.com/mschulkind-oss/flapboard/internal/model"

// The bridge build does not model watcher rules or terminal timestamps, so the projection columns stay
// empty. Canonical frontmatter keeps both values verbatim through UnknownFrontmatter.
func ticketWatcherRuleColumns(model.Ticket) (string, string) { return "", "" }

func hydrateWatcherRuleColumns(*model.Ticket, string, string) {}
