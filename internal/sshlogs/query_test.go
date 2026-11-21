package sshlogs

import "testing"

func TestParseQuery(t *testing.T) {
	q, err := ParseQuery("tail -n 200 orders | grep -F 'req-7A3'", 200)
	if err != nil || q != (Query{Source: "orders", Lines: 200, Contains: "req-7A3"}) {
		t.Fatalf("query = %#v, error = %v", q, err)
	}
	for _, input := range []string{
		"tail -n 201 orders",
		"tail /var/log/orders",
		"tail orders > outfile",
		"tail orders; tail other",
		"tail orders &",
		"tail orders | grep -F \"$pattern\"",
		"tail orders | grep -F 'id' | head",
		"tail orders # comment",
	} {
		if _, err := ParseQuery(input, 200); err == nil {
			t.Errorf("accepted invalid query %q", input)
		}
	}
}

func TestFilterSnapshotKeepsLatestMatches(t *testing.T) {
	r := filterSnapshot([]byte("first hit\nignore\nnew hit\n"), Query{Lines: 3, Contains: "hit"}, 8)
	if r.Scanned != 3 || r.Matched != 2 || len(r.Lines) != 1 || r.Lines[0] != "new hit" || !r.Truncated {
		t.Fatalf("result = %#v", r)
	}
}
