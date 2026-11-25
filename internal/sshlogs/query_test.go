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

func TestFilterSnapshotRespectsLinesAbove20(t *testing.T) {
	var data []byte
	for i := 0; i < 50; i++ {
		data = append(data, []byte("line\n")...)
	}
	r := filterSnapshot(data, Query{Lines: 40}, 64<<10)
	if r.Scanned != 40 || r.Matched != 40 || len(r.Lines) != 40 || r.Truncated {
		t.Fatalf("result = %#v", r)
	}
}

func TestParseContainersFiltersPolicy(t *testing.T) {
	raw := []byte("api-1\tnginx:latest\tUp 2 hours\t80/tcp\ndb-1\tpostgres:16\tUp 5 days\t5432/tcp\nworker\tapp:dev\tExited (0)\t\n")
	got := parseContainers(raw, DockerPolicy{Enabled: true, Containers: []string{"api-*", "worker"}})
	if len(got) != 2 || got[0].Name != "api-1" || got[1].Name != "worker" {
		t.Fatalf("containers = %#v", got)
	}
}

func TestFilterSnapshotStripsANSIAndScansBeforeContains(t *testing.T) {
	raw := []byte("\x1b[31mERROR\x1b[0m old failure\r\n   \r\n\ninfo 1\ninfo 2\ninfo 3\ninfo 4\ninfo 5\n\x1b[1;33mWARN\x1b[0m tail\n")
	r := filterSnapshot(raw, Query{Lines: 2, Contains: "ERROR"}, 64<<10)
	if r.Scanned != 7 || r.Matched != 1 || len(r.Lines) != 1 || r.Lines[0] != "ERROR old failure" || r.Truncated {
		t.Fatalf("result = %#v", r)
	}
}

func TestFilterSnapshotPagination(t *testing.T) {
	raw := []byte("err 1\ninfo\nerr 2\nerr 3\nerr 4\nerr 5\n")
	p1 := filterSnapshot(raw, Query{Lines: 2, Offset: 0, Contains: "err"}, 64<<10)
	if p1.Matched != 5 || len(p1.Lines) != 2 || p1.Lines[0] != "err 4" || p1.Lines[1] != "err 5" || !p1.HasMore || p1.NextOffset != 2 {
		t.Fatalf("page 1 = %#v", p1)
	}
	p2 := filterSnapshot(raw, Query{Lines: 2, Offset: p1.NextOffset, Contains: "err"}, 64<<10)
	if p2.Matched != 5 || len(p2.Lines) != 2 || p2.Lines[0] != "err 2" || p2.Lines[1] != "err 3" || !p2.HasMore || p2.NextOffset != 4 {
		t.Fatalf("page 2 = %#v", p2)
	}
	p3 := filterSnapshot(raw, Query{Lines: 2, Offset: p2.NextOffset, Contains: "err"}, 64<<10)
	if p3.Matched != 5 || len(p3.Lines) != 1 || p3.Lines[0] != "err 1" || p3.HasMore || p3.NextOffset != 0 {
		t.Fatalf("page 3 = %#v", p3)
	}
}
