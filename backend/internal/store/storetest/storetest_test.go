package storetest

import "testing"

// Every test gets a database of its own: a row one writes must not show in
// the next one's copy.
func TestOpen_copiesAreIndependent(t *testing.T) {
	a, b := Open(t), Open(t)
	if _, err := a.Exec(`INSERT INTO users (id, oidc_subject, username, role) VALUES ('u1', 's1', 'alice', 'user')`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := b.QueryRow(`SELECT COUNT(*) FROM users`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("users in the other copy = %d, %v; want an empty, migrated database", n, err)
	}
}
