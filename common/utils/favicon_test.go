package utils

import "testing"

func TestResolveIconURL(t *testing.T) {
	cases := []struct{ base, href, want string }{
		{"http://h:8080", "/favicon.ico", "http://h:8080/favicon.ico"},
		{"http://h:8080", "/i.png?v=2", "http://h:8080/i.png?v=2"},
		{"http://h:8080", "https://cdn.example.com/i.ico", "https://cdn.example.com/i.ico"},
		{"http://h:8080", "//cdn.example.com/i.ico", "http://cdn.example.com/i.ico"},
		{"http://h:8080/app/", "i.ico", "http://h:8080/app/i.ico"},
	}
	for _, c := range cases {
		got, err := resolveIconURL(c.base, c.href)
		if err != nil || got != c.want {
			t.Errorf("resolveIconURL(%q,%q)=%q,%v want %q", c.base, c.href, got, err, c.want)
		}
	}
}
