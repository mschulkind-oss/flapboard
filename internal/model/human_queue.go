package model

import (
	"sort"
	"strings"
)

// HumanPriorityRank orders priorities for the Needs You queue: urgent first, low last.
// Unknown values sort after every known priority.
func HumanPriorityRank(p string) int {
	switch p {
	case "urgent":
		return 0
	case "high":
		return 1
	case "normal":
		return 2
	case "low":
		return 3
	default:
		return 4
	}
}

// HumanQueueLess reports whether a sorts before b in the Needs You queue: priority bucket, then
// present human_rank ascending (unranked tickets follow every ranked ticket inside the bucket),
// then created_at ascending, then canonical ID ascending.
func HumanQueueLess(a, b Ticket) bool {
	if pa, pb := HumanPriorityRank(a.Priority), HumanPriorityRank(b.Priority); pa != pb {
		return pa < pb
	}
	switch {
	case TicketHumanRank(a) != nil && TicketHumanRank(b) == nil:
		return true
	case TicketHumanRank(a) == nil && TicketHumanRank(b) != nil:
		return false
	case TicketHumanRank(a) != nil && TicketHumanRank(b) != nil && *TicketHumanRank(a) != *TicketHumanRank(b):
		return *TicketHumanRank(a) < *TicketHumanRank(b)
	}
	if !a.CreatedAt.Equal(b.CreatedAt) {
		return a.CreatedAt.Before(b.CreatedAt)
	}
	return a.ID < b.ID
}

// SortHumanQueue orders tickets in place by HumanQueueLess.
func SortHumanQueue(ts []Ticket) {
	sort.SliceStable(ts, func(i, j int) bool { return HumanQueueLess(ts[i], ts[j]) })
}

// IsHumanRequest reports whether a canonical ticket belongs to the Needs You request set: it carries
// request.yaml, is open, and is not a draft.
func IsHumanRequest(t Ticket) bool {
	return t.Request != nil && t.Status == "open" && !t.Draft
}

// SelfFiled reports whether a ticket was filed by the project it belongs to. The canonical project of
// the request requester decides when it names a project; otherwise the reporter's canonical project
// decides. It is true when that project equals the ticket's project, and false when neither identity
// carries a project. Compute it from the canonical ticket, before any request redaction.
func SelfFiled(t Ticket) bool {
	owner := ""
	if t.Request != nil {
		owner = CanonicalProject(t.Request.Requester)
	}
	if owner == "" {
		owner = CanonicalProject(t.Reporter)
	}
	return owner != "" && owner == strings.ToLower(strings.TrimSpace(t.Project))
}
