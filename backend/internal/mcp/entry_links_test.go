package mcp

import "testing"

// EntryLinks is true only when the server is trusted too: an untrusted
// server's links are outside text.
func TestServiceEntryLinksNeedsTrust(t *testing.T) {
	svc := &Service{cfg: Config{Servers: map[string]ServerConfig{
		"both":      {TrustInstructions: true, EntryLinks: true},
		"untrusted": {EntryLinks: true},
		"trusted":   {TrustInstructions: true},
	}}}
	for _, c := range []struct {
		server string
		want   bool
	}{
		{"both", true},
		{"untrusted", false},
		{"trusted", false},
	} {
		if got := svc.EntryLinks(c.server); got != c.want {
			t.Errorf("EntryLinks(%q) = %v, want %v", c.server, got, c.want)
		}
	}
}

// An entry-link server's result may carry a source for every entry of a long
// list; any other server keeps the small cap. Only the trusted form counts,
// like Service.EntryLinks.
func TestServerConfigSourceLimit(t *testing.T) {
	for _, c := range []struct {
		name string
		cfg  ServerConfig
		want int
	}{
		{"entry links", ServerConfig{TrustInstructions: true, EntryLinks: true}, maxEntrySources},
		{"entry links without trust", ServerConfig{EntryLinks: true}, maxStructuredSources},
	} {
		if got := c.cfg.sourceLimit(); got != c.want {
			t.Errorf("%s: sourceLimit() = %d, want %d", c.name, got, c.want)
		}
	}
}
