package server

import (
	"net/http/httptest"
	"net/url"
	"testing"
)

func FuzzParseListFilterAndSince(f *testing.F) {
	f.Add("open,triaged", "bug", "cli,ux", "10", "2026-01-01T00:00:00Z", "siding", "", "epoch1:42")
	f.Add("all", "feature", "", "-1", "not-a-date", "invalid", "flapboard", "0")
	f.Add("closed", "", "a,b,c", "abc", "", "project", "tillr", "bad:cursor")
	f.Fuzz(func(t *testing.T, status, kind, topic, limit, updatedSince, projType, scopeProject, rawSince string) {
		v := url.Values{}
		if status != "" {
			v.Set("status", status)
		}
		if kind != "" {
			v.Set("kind", kind)
		}
		if topic != "" {
			v.Set("topic", topic)
		}
		if limit != "" {
			v.Set("limit", limit)
		}
		if updatedSince != "" {
			v.Set("updated_since", updatedSince)
		}
		if projType != "" {
			v.Set("type", projType)
		}
		req := httptest.NewRequest("GET", "/v1/tickets?"+v.Encode(), nil)
		flt, err := parseListFilter(req, scopeProject)
		if err == nil && scopeProject != "" {
			if len(flt.Projects) != 1 || flt.Projects[0] != scopeProject {
				t.Fatalf("scopeProject=%q not enforced: got %v", scopeProject, flt.Projects)
			}
		}
		_, _, _, _ = parseSince(rawSince)
	})
}
