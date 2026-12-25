//go:build !bridge_only

package model

// TicketHumanRank returns the Needs You rank of a ticket, nil when unranked.
func TicketHumanRank(t Ticket) *int64 { return t.HumanRank }

// SetTicketHumanRank sets or clears (nil) the Needs You rank of a ticket.
func SetTicketHumanRank(t *Ticket, r *int64) { t.HumanRank = r }
