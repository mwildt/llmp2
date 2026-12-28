package proxy

import "testing"

func TestVirtualGroups(t *testing.T) {
	cs := NewMemoryConfig()
	u1, _ := cs.Add(UpstreamInput{Name: "a", BaseURL: "https://a/v1", Models: []string{"m1"}})
	u2, _ := cs.Add(UpstreamInput{Name: "b", BaseURL: "https://b/v1", Models: []string{"m1"}})

	// group claims m1 with priority order b -> a
	g, err := cs.AddGroup(Group{Name: "g1", Strategy: StrategyPriority, Members: []string{u2.ID, u1.ID}, Models: []string{"m1"}})
	if err != nil {
		t.Fatal(err)
	}

	cands := cs.Candidates("m1")
	if len(cands) != 2 || cands[0].ID != u2.ID {
		t.Fatalf("priority order = %v", ids(cands))
	}

	// members not offering the model are skipped
	_, _ = cs.Update(u2.ID, UpstreamInput{Name: "b", BaseURL: "https://b/v1", Models: []string{"other"}})
	cands = cs.Candidates("m1")
	if len(cands) != 1 || cands[0].ID != u1.ID {
		t.Fatalf("after model change = %v", ids(cands))
	}
	_, _ = cs.Update(u2.ID, UpstreamInput{Name: "b", BaseURL: "https://b/v1", Models: []string{"m1"}})

	// round robin rotates
	if _, err := cs.UpdateGroup(g.ID, Group{Name: "g1", Strategy: StrategyRoundRobin, Members: []string{u1.ID, u2.ID}, Models: []string{"m1"}}); err != nil {
		t.Fatal(err)
	}
	first := cs.Candidates("m1")[0].ID
	second := cs.Candidates("m1")[0].ID
	if first == second {
		t.Fatalf("round robin did not rotate: %s %s", first, second)
	}

	// unknown member is rejected
	if _, err := cs.AddGroup(Group{Name: "bad", Members: []string{"nope"}, Models: []string{"m1"}}); err == nil {
		t.Fatal("expected error for unknown member")
	}

	// deleting the group falls back to plain upstream candidates
	if err := cs.DeleteGroup(g.ID); err != nil {
		t.Fatal(err)
	}
	if len(cs.Candidates("m1")) != 2 {
		t.Fatal("fallback candidates wrong")
	}
	if err := cs.DeleteGroup(g.ID); err != ErrUnknownGroup {
		t.Fatalf("second delete = %v", err)
	}
}

func ids(cands []Upstream) []string {
	out := make([]string, 0, len(cands))
	for _, c := range cands {
		out = append(out, c.ID)
	}
	return out
}
