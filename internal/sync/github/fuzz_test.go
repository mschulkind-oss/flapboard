package github

import "testing"

func FuzzParseGitHubOutputs(f *testing.F) {
	f.Add([]byte(`{"data":{"repository":{"issues":{"nodes":[]}}}}`), "mschulkind-oss/flapboard", "Bug title", "Body text")
	f.Add([]byte(`https://github.com/mschulkind-oss/flapboard/issues/42#issuecomment-12345`), "owner/repo", "t", "b")
	f.Add([]byte(`octocat`), "owner/repo", "", "")
	f.Add([]byte(`not json at all`), "", "a\nb", "c&d=e")
	f.Add([]byte{}, "invalid/repo/extra", "", "")
	f.Fuzz(func(t *testing.T, out []byte, repo, title, body string) {
		_, _ = parseResponse(out)
		_, _ = parseCommentPermalink(out)
		_ = parseGHAuthUser(out)
		_, _ = parseCreatedIssueURL(repo, out)
		_ = PrefilledIssueURL(repo, title, body)
	})
}
