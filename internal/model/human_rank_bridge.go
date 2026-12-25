//go:build bridge_only

package model

// Bridge builds omit the human_rank feature field; rank is never known here, so reads yield nil and
// writes are dropped. The value still round-trips through UnknownFrontmatter on ordinary rewrites.

// TicketHumanRank always reports an unranked ticket in bridge builds.
func TicketHumanRank(Ticket) *int64 { return nil }

// SetTicketHumanRank is a no-op in bridge builds.
func SetTicketHumanRank(*Ticket, *int64) {}
