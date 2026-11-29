package mcp

import "testing"

// The file shape carries entryLinks through to ServerConfig like the other
// flags.
func TestLoadServersFromFile_entryLinks(t *testing.T) {
	path := writeTempFile(t, `{
	  "mcpServers": {
	    "flagged": { "url": "https://a.example/mcp", "trustInstructions": true, "entryLinks": true },
	    "plain": { "url": "https://b.example/mcp" }
	  }
	}`)
	servers, err := LoadServersFromFile(path, fakeEnv(nil))
	if err != nil {
		t.Fatalf("LoadServersFromFile() error = %v", err)
	}
	if !servers["flagged"].EntryLinks || !servers["flagged"].TrustInstructions {
		t.Fatalf("flagged = %#v", servers["flagged"])
	}
	if servers["plain"].EntryLinks {
		t.Fatalf("plain server carries EntryLinks: %#v", servers["plain"])
	}
}

// EntryLinks is true only when the server is trusted too: an untrusted
// server's links are outside text.
func TestServiceEntryLinksNeedsTrust(t *testing.T) {
	svc := &Service{cfg: Config{Servers: map[string]ServerConfig{
		"both":      {TrustInstructions: true, EntryLinks: true},
		"untrusted": {EntryLinks: true},
		"trusted":   {TrustInstructions: true},
		"empty":     {},
	}}}
	for _, c := range []struct {
		server string
		want   bool
	}{
		{"both", true},
		{"untrusted", false},
		{"trusted", false},
		{"empty", false},
		{"missing", false},
	} {
		if got := svc.EntryLinks(c.server); got != c.want {
			t.Errorf("EntryLinks(%q) = %v, want %v", c.server, got, c.want)
		}
	}
	if (*Service)(nil).EntryLinks("both") {
		t.Error("nil Service reported entry links")
	}
}

// loom's own sidecar writes each entry as a markdown link on its title.
func TestTunewireConfigsCarryEntryLinks(t *testing.T) {
	if !TunewireLibraryServerConfig("http://t", "tok", nil).EntryLinks {
		t.Error("library config lacks EntryLinks")
	}
	if !TunewireCatalogServerConfig("http://t", "tok").EntryLinks {
		t.Error("catalog config lacks EntryLinks")
	}
}
