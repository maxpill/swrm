package lexers

import (
	"slices"
	"strings"
	"testing"

	"github.com/alecthomas/chroma/v2"
	upstream "github.com/alecthomas/chroma/v2/lexers"
)

// The copy differs from upstream in when its registry is built, and has no Jungle.
func TestSameLexersAsUpstream(t *testing.T) {
	noJungle := func(names []string) []string {
		return slices.DeleteFunc(names, func(n string) bool { return strings.EqualFold(n, "jungle") })
	}
	want, got := noJungle(upstream.Names(true)), Names(true)
	slices.Sort(want)
	slices.Sort(got)
	if !slices.Equal(want, got) {
		t.Fatalf("names differ: %d here, %d upstream", len(got), len(want))
	}
	const code = "package main\n// hi\nfunc main() { x := \"a\" + 1 }\n# c\nSELECT * FROM t;\n"
	for _, name := range noJungle(upstream.Names(false)) {
		a, errA := chroma.Tokenise(upstream.Get(name), nil, code)
		b, errB := chroma.Tokenise(Get(name), nil, code)
		if (errA == nil) != (errB == nil) || !slices.Equal(a, b) {
			t.Errorf("%s tokenises differently", name)
		}
	}
}
