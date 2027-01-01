package database

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTaskStore_SearchTreatsLikeWildcardsLiterally(t *testing.T) {
	ts, _, cleanup := newTestDB(t)
	defer cleanup()

	require.NoError(t, ts.CreateUser(&User{UserID: "u21", Username: "likeuser", Email: "like@t.com"}))

	titles := map[string]string{
		"like-1": "scan_report",
		"like-2": "scanXreport",
		"like-3": "100% done",
		"like-4": "100 percent done",
		"like-5": "path\\to",
	}
	for id, title := range titles {
		s := newTestSession(id, "likeuser", "mcp_scan")
		s.Title = title
		s.Content = "content"
		require.NoError(t, ts.CreateSession(s))
	}

	cases := []struct {
		query string
		want  []string
	}{
		{"scan_report", []string{"like-1"}},
		{"100%", []string{"like-3"}},
		{"\\", []string{"like-5"}},
	}
	for _, c := range cases {
		results, total, err := ts.SearchUserSessionsSimple("likeuser", SimpleSearchParams{Query: c.query, Page: 1, PageSize: 10})
		require.NoError(t, err)
		got := []string{}
		for _, r := range results {
			got = append(got, r.ID)
		}
		assert.Equal(t, int64(len(c.want)), total, "query %q", c.query)
		assert.ElementsMatch(t, c.want, got, "query %q", c.query)
	}
}
