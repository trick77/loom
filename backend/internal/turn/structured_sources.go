package turn

import (
	"fmt"
	"net/url"
	"strings"

	"github.com/trick77/loom/internal/mcp"
)

// relabelStructuredSources registers the sources an MCP tool returned in
// structuredContent and prepends a header naming each one's [n] marker and
// title, so any server that follows the convention feeds the sources sidebar
// and inline citations. The header is the only numbering the model sees for
// these results (servers list results unnumbered, in sources order): a
// server's own "1." next to loom's markers would collide with earlier
// sources' [n]. The text itself is never rewritten — a numbered list inside a
// result (chapters, key points) reaches the model as the server wrote it.
func relabelStructuredSources(output string, sources []mcp.Source, reg *webSourceRegistry) string {
	var header strings.Builder
	for _, src := range sources {
		idx, ok := reg.addSource(src)
		if !ok {
			continue
		}
		if title := strings.TrimSpace(src.Title); title != "" {
			fmt.Fprintf(&header, "Source [%d]: %s — %s\n", idx, title, strings.TrimSpace(src.URL))
		} else {
			fmt.Fprintf(&header, "Source [%d]: %s\n", idx, strings.TrimSpace(src.URL))
		}
	}
	if header.Len() == 0 {
		return output
	}
	return header.String() + "\n" + output
}

// registerStructuredSources registers a result's sources without numbering
// them for the model: an entry-link server's entries carry their link on
// the title, and a "Source [n]" line beside them would ask for the marker
// entryLinkRule says not to give.
func registerStructuredSources(sources []mcp.Source, reg *webSourceRegistry) {
	for _, src := range sources {
		if idx, ok := reg.addSource(src); ok {
			reg.markEntry(idx, src.URL)
		}
	}
}

// markEntry flags the registry entry at idx as one an entry-link server returned
// and records the URL as the server spelled it. The UI footnotes an entry by
// exact equality of the link in the answer and the citation's URL, but the
// registry dedupes on a normalized key and keeps the first raw spelling: a web
// tool may have registered the same page first as "…/123/", which would leave
// the server's "…/123" link unmatched.
func (r *webSourceRegistry) markEntry(idx int, rawURL string) {
	pos := idx - r.offset - 1
	if pos < 0 || pos >= len(r.sources) {
		return
	}
	r.sources[pos].Entry = true
	if url := strings.TrimSpace(rawURL); url != "" {
		r.sources[pos].URL = url
	}
}

// addSource registers a structured source. The server's label, when given,
// replaces the host-derived one: it names the source better than a domain
// can (a channel on a self-hosted library rather than the library's host).
func (r *webSourceRegistry) addSource(src mcp.Source) (int, bool) {
	idx, ok := r.addDetailed(src.URL, src.Title, src.Snippet, "")
	if !ok {
		return 0, false
	}
	if pos := idx - r.offset - 1; pos >= 0 && pos < len(r.sources) {
		if label := strings.TrimSpace(src.Label); label != "" {
			r.sources[pos].Label = label
		}
		if image := httpsURL(src.Image); image != "" && r.sources[pos].Image == "" {
			r.sources[pos].Image = image
		}
		if src.Product != nil && r.sources[pos].Product == nil {
			r.sources[pos].Product = src.Product
		}
	}
	return idx, true
}

// httpsURL returns raw when it is an absolute https URL, else "": a server's
// image URL is fetched by loom's image proxy, so nothing else gets that far.
func httpsURL(raw string) string {
	raw = strings.TrimSpace(raw)
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.Host == "" {
		return ""
	}
	return raw
}
