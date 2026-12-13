package domainsearch

import (
	"slices"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	for _, bad := range []string{"", "!!!", "a", "中", strings.Repeat("字", 65), strings.Repeat("go ", 9), "\xff"} {
		if _, err := Parse(bad); err != ErrInvalidQuery {
			t.Errorf("accepted %q", bad)
		}
	}
	q, err := Parse(" Go并发 C++ C# AI ")
	if err != nil || !slices.Equal(q.Terms, []string{"go", "并发", "c++", "c#", "ai"}) {
		t.Fatal(q, err)
	}
}
