package model

import (
	"errors"
	"testing"
	"time"
)

func TestTicketRevisionClassify(t *testing.T) {
	base := time.Date(2026, 12, 19, 10, 4, 5, 0, time.UTC)
	now := base.Add(time.Hour)
	tok := func(id string, upd time.Time, n int, read time.Time) TicketRevision {
		return TicketRevision{TicketID: id, UpdatedAt: upd, CommentNum: n, ReadAt: read}
	}
	cases := []struct {
		name    string
		rev     TicketRevision
		aliases []string
		upd     time.Time
		maxN    int
		want    RevisionOutcome
		invalid bool
	}{
		{name: "unchanged", rev: tok("TILLR-14", base, 7, base.Add(time.Minute)), upd: base, maxN: 7, want: RevisionUnchanged},
		{name: "later updated_at is changed", rev: tok("TILLR-14", base, 7, base.Add(time.Minute)), upd: base.Add(time.Second), maxN: 7, want: RevisionChanged},
		{name: "higher comment number is changed", rev: tok("TILLR-14", base, 6, base.Add(time.Minute)), upd: base, maxN: 7, want: RevisionChanged},
		{name: "later updated_at and higher comment number is changed", rev: tok("TILLR-14", base, 6, base.Add(time.Minute)), upd: base.Add(time.Second), maxN: 7, want: RevisionChanged},
		{name: "token updated_at later than ticket is changed", rev: tok("TILLR-14", base.Add(time.Second), 7, base.Add(time.Minute)), upd: base, maxN: 7, want: RevisionChanged},
		{name: "read_at before token updated_at is unchanged when updated_at and comments match", rev: tok("TILLR-14", base.Add(time.Second), 7, base), upd: base.Add(time.Second), maxN: 7, want: RevisionUnchanged},
		{name: "alias is valid", rev: tok("TILLR-3", base, 0, base), aliases: []string{"TILLR-3"}, upd: base, maxN: 0, want: RevisionUnchanged},
		{name: "other ticket is invalid", rev: tok("TILLR-99", base, 7, base), upd: base, maxN: 7, invalid: true},
		{name: "comment above ticket is invalid", rev: tok("TILLR-14", base, 8, base), upd: base, maxN: 7, invalid: true},
		{name: "read_at in future is invalid", rev: tok("TILLR-14", base, 7, now.Add(time.Hour)), upd: base, maxN: 7, invalid: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := ClassifyTicketRevision(tc.rev, "TILLR-14", tc.aliases, tc.upd, tc.maxN, now)
			if tc.invalid {
				if !errors.Is(err, ErrInvalidRevision) {
					t.Fatalf("err = %v, want ErrInvalidRevision", err)
				}
				return
			}
			if err != nil || got != tc.want {
				t.Fatalf("got (%v, %v), want (%v, nil)", got, err, tc.want)
			}
		})
	}
}

func TestTicketRevisionRoundTripAndMalformed(t *testing.T) {
	in := TicketRevision{TicketID: "TILLR-14", UpdatedAt: time.Date(2026, 12, 19, 10, 4, 5, 0, time.UTC), CommentNum: 0, ReadAt: time.Date(2026, 12, 19, 10, 6, 31, 208710000, time.UTC)}
	raw := FormatTicketRevision(in)
	if raw != "TILLR-14~2026-12-19T10:04:05Z~c0~2026-12-19T10:06:31.20871Z" {
		t.Fatalf("format = %q", raw)
	}
	out, err := ParseTicketRevision(raw)
	if err != nil || !out.ReadAt.Equal(in.ReadAt) || out.CommentNum != 0 || out.TicketID != in.TicketID || !out.UpdatedAt.Equal(in.UpdatedAt) {
		t.Fatalf("parse = %+v, %v", out, err)
	}
	for _, bad := range []string{"", "TILLR-14", "TILLR-14~x~c1~y", "TILLR-14~2026-12-19T10:04:05Z~7~2026-12-19T10:06:31Z", "TILLR-14~2026-12-19T10:04:05Z~c-1~2026-12-19T10:06:31Z", "TILLR-14~2026-12-19T10:04:05Z~c+1~2026-12-19T10:06:31Z", "TILLR-14~2026-12-19T10:04:05Z~c-0~2026-12-19T10:06:31Z", "TILLR-14~2026-12-19T10:04:05Z~c01~2026-12-19T10:06:31Z", "TILLR-14~0001-01-01T00:00:00Z~c1~2026-12-19T10:06:31Z", "TILLR-14~2026-12-19T10:04:05Z~c1~0001-01-01T00:00:00Z", "TILLR-14~2026-12-19T10:04:05Z~c~2026-12-19T10:06:31Z"} {
		if _, err := ParseTicketRevision(bad); !errors.Is(err, ErrInvalidRevision) {
			t.Errorf("ParseTicketRevision(%q) err = %v, want ErrInvalidRevision", bad, err)
		}
	}
}
