package store

import (
	"path/filepath"
	"testing"
	"time"
)

func newTestStore(t *testing.T) *Store {
	t.Helper()
	st, err := New(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	return st
}

func ms(n int64) time.Time { return time.UnixMilli(n).UTC() }

func TestCacheAndSearch(t *testing.T) {
	st := newTestStore(t)
	const acct = "primary"
	chID := "200000000000000001"
	if err := st.UpsertGuild(acct, Guild{ID: "900000000000000001", Name: "Test Guild"}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertChannel(acct, Channel{
		ID: chID, Type: 1, DisplayName: "Alice",
		Recipients: []User{{ID: "300000000000000001", Username: "alice", DisplayName: "Alice"}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertUser(acct, User{ID: "300000000000000001", Username: "alice", DisplayName: "Alice"}); err != nil {
		t.Fatal(err)
	}
	msg := Message{
		ID: "100000000000000001", ChannelID: chID, AuthorID: "300000000000000001",
		AuthorName: "Alice", Content: "hello cache", Timestamp: ms(1_000),
	}
	if err := st.UpsertMessage(acct, msg); err != nil {
		t.Fatal(err)
	}

	ch, err := st.GetChannel(acct, chID)
	if err != nil {
		t.Fatal(err)
	}
	if ch.Kind != "dm" || ch.DisplayName != "Alice" || len(ch.Recipients) != 1 {
		t.Fatalf("channel = %+v", ch)
	}

	got, err := st.GetMessage(acct, chID, msg.ID)
	if err != nil {
		t.Fatal(err)
	}
	if got.Content != "hello cache" || got.AuthorName != "Alice" {
		t.Fatalf("message = %+v", got)
	}

	found, err := st.SearchMessages(acct, "cache", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(found) != 1 || found[0].ID != msg.ID {
		t.Fatalf("search = %+v", found)
	}

	// LIKE wildcards in user input are literal.
	if found, err := st.SearchMessages(acct, "%", "", 10); err != nil {
		t.Fatal(err)
	} else if len(found) != 0 {
		t.Fatalf("wildcard search = %+v", found)
	}

	channels, err := st.SearchChannels(acct, "ali", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(channels) != 1 || channels[0].ID != chID {
		t.Fatalf("channels = %+v", channels)
	}

	users, err := st.FindUsers(acct, "alice", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(users) != 1 || users[0].ID != "300000000000000001" {
		t.Fatalf("users = %+v", users)
	}

	if err := st.DeleteMessage(acct, chID, msg.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetMessage(acct, chID, msg.ID); err == nil {
		t.Fatal("message should be deleted from the cache")
	}
}

func TestPruneByAge(t *testing.T) {
	st := newTestStore(t)
	const acct = "primary"
	old := time.Now().UTC().AddDate(0, 0, -40)
	if err := st.UpsertMessage(acct, Message{ID: "100000000000000001", ChannelID: "1", Content: "old", Timestamp: old}); err != nil {
		t.Fatal(err)
	}
	if err := st.UpsertMessage(acct, Message{ID: "100000000000000002", ChannelID: "1", Content: "new", Timestamp: time.Now()}); err != nil {
		t.Fatal(err)
	}

	result, err := st.Prune(acct, PrunePolicy{RetentionDays: 30})
	if err != nil {
		t.Fatal(err)
	}
	if result.ByAge != 1 || result.Deleted != 1 {
		t.Fatalf("result = %+v", result)
	}
	if _, err := st.GetMessage(acct, "1", "100000000000000001"); err == nil {
		t.Fatal("old message survived")
	}
	if _, err := st.GetMessage(acct, "1", "100000000000000002"); err != nil {
		t.Fatalf("new message removed: %v", err)
	}
}

func TestPrunePerChannelAndTotal(t *testing.T) {
	st := newTestStore(t)
	const acct = "primary"
	now := time.Now().UTC()
	for i := 1; i <= 4; i++ {
		id := "10000000000000000" + string(rune('0'+i))
		if err := st.UpsertMessage(acct, Message{ID: id, ChannelID: "1", Content: "a", Timestamp: now.Add(time.Duration(i) * time.Second)}); err != nil {
			t.Fatal(err)
		}
	}
	for i := 1; i <= 2; i++ {
		id := "20000000000000000" + string(rune('0'+i))
		if err := st.UpsertMessage(acct, Message{ID: id, ChannelID: "2", Content: "b", Timestamp: now.Add(time.Duration(i) * time.Second)}); err != nil {
			t.Fatal(err)
		}
	}

	result, err := st.Prune(acct, PrunePolicy{MaxPerChannel: 2, MaxTotal: 3})
	if err != nil {
		t.Fatal(err)
	}
	if result.ByChannel != 2 {
		t.Fatalf("by_channel = %d, want 2", result.ByChannel)
	}
	if result.ByTotal != 1 {
		t.Fatalf("by_total = %d, want 1", result.ByTotal)
	}

	// Only the three newest rows survive.
	for _, tc := range []struct{ channel, id string }{
		{"1", "100000000000000001"},
		{"1", "100000000000000002"},
		{"2", "200000000000000001"},
	} {
		if _, err := st.GetMessage(acct, tc.channel, tc.id); err == nil {
			t.Fatalf("unexpected survivor %s", tc.id)
		}
	}
	for _, tc := range []struct{ channel, id string }{
		{"1", "100000000000000003"},
		{"1", "100000000000000004"},
		{"2", "200000000000000002"},
	} {
		if _, err := st.GetMessage(acct, tc.channel, tc.id); err != nil {
			t.Fatalf("expected %s to survive: %v", tc.id, err)
		}
	}
}

func TestAccountsAreIsolated(t *testing.T) {
	st := newTestStore(t)
	now := time.Now().UTC()
	for _, acct := range []string{"alpha", "beta"} {
		if err := st.UpsertMessage(acct, Message{
			ID: "100000000000000001", ChannelID: "chan", Content: "shared", Timestamp: now,
		}); err != nil {
			t.Fatal(err)
		}
	}
	if err := st.UpsertMessage("alpha", Message{
		ID: "100000000000000002", ChannelID: "chan", Content: "only-alpha", Timestamp: now,
	}); err != nil {
		t.Fatal(err)
	}

	alpha, err := st.SearchMessages("alpha", "shared", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(alpha) != 1 {
		t.Fatalf("alpha search = %+v", alpha)
	}
	beta, err := st.SearchMessages("beta", "alpha", "", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(beta) != 0 {
		t.Fatalf("beta must not see alpha rows: %+v", beta)
	}

	if err := st.DeleteAccount("beta"); err != nil {
		t.Fatal(err)
	}
	if _, err := st.GetMessage("beta", "chan", "100000000000000001"); err == nil {
		t.Fatal("beta cache should be empty")
	}
	if _, err := st.GetMessage("alpha", "chan", "100000000000000001"); err != nil {
		t.Fatalf("alpha cache should survive: %v", err)
	}
}
