package main

import (
	"os"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// env_file hands loom every .env key: over it, loom sees only whether a
// vendor key is set, never the key; the sidecar gets the key.
func TestComposeKeepsSidecarKeysFromLoom(t *testing.T) {
	for _, path := range []string{"../../../compose.yaml", "../../../compose.dev.yaml"} {
		compose := readRepoFile(t, path)
		for _, want := range []string{
			`BACKEND_IMAGE_GEN_API_KEY: "${BACKEND_IMAGE_GEN_API_KEY:+set}"`,
			`IMAGEGEN_API_KEY: "${BACKEND_IMAGE_GEN_API_KEY:-}"`,
			`BACKEND_TAVILY_API_KEY: "${BACKEND_TAVILY_API_KEY:+set}"`,
			`SEARCH_TAVILY_API_KEY: "${BACKEND_TAVILY_API_KEY:-}"`,
		} {
			if !strings.Contains(compose, want) {
				t.Fatalf("%s lacks %s", path, want)
			}
		}
	}
}

// Loom must send the token obscura expects. Production: loom reads it from
// .env via env_file (an environment entry would override that), obscura gets
// the same .env value, with no default. Dev: one literal on both sides.
func TestComposeSharesObscuraToken(t *testing.T) {
	read := func(path string) string { return readRepoFile(t, path) }

	prod := read("../../../compose.yaml")
	loom := composeService(t, prod, "loom")
	if !strings.Contains(loom, "\n      - path: .env\n") {
		t.Fatal("compose.yaml: loom must load .env through env_file")
	}
	if strings.Contains(loom, "BACKEND_OBSCURA_MCP_TOKEN:") {
		t.Fatal("compose.yaml: loom must take BACKEND_OBSCURA_MCP_TOKEN from env_file, not set it")
	}
	if !strings.Contains(composeService(t, prod, "obscura"), "\n      OBSCURA_MCP_TOKEN: \"${BACKEND_OBSCURA_MCP_TOKEN:?") {
		t.Fatal("compose.yaml: obscura must read OBSCURA_MCP_TOKEN from BACKEND_OBSCURA_MCP_TOKEN, required")
	}

	dev := read("../../../compose.dev.yaml")
	value := func(service, key string) string {
		m := regexp.MustCompile(`(?m)^      ` + key + `: (\S+)$`).FindStringSubmatch(composeService(t, dev, service))
		if m == nil {
			t.Fatalf("compose.dev.yaml: %s sets no %s", service, key)
		}
		return m[1]
	}
	if l, o := value("loom", "BACKEND_OBSCURA_MCP_TOKEN"), value("obscura", "OBSCURA_MCP_TOKEN"); l != o || len(l) < 32 {
		t.Fatalf("compose.dev.yaml: loom sends %q, obscura expects %q; want one value of 32+ characters", l, o)
	}
}

// The single loom image is reached only via Traefik: no service publishes
// host ports.
func TestProductionComposePublishesNoHostPorts(t *testing.T) {
	if strings.Contains(readRepoFile(t, "../../../compose.yaml"), "\n    ports:") {
		t.Fatal("no production service may publish host ports; Traefik fronts loom directly")
	}
}

// The sandbox runs model-written code. Its isolation is part of compose, so
// these settings are pinned: a plain container with nothing on the host, no
// SYS_ADMIN, no egress, no data volume.
func TestProductionComposeIsolatesTheSandbox(t *testing.T) {
	compose := readRepoFile(t, "../../../compose.yaml")
	service := composeService(t, compose, "sandbox")
	for _, want := range []string{
		"image: ghcr.io/trick77/loom-sandbox:latest",
		"read_only: true",
		"cap_drop: [ALL]",
		"- no-new-privileges:true",
		"mem_limit: 4g",
	} {
		if !strings.Contains(service, want) {
			t.Fatalf("sandbox service missing %q", want)
		}
	}
	networks := service[strings.Index(service, "\n    networks:"):]
	networks = networks[:strings.Index(networks, "\n    labels:")]
	if strings.TrimSpace(networks) != "networks:\n      - sandbox" {
		t.Fatalf("sandbox must join only the sandbox network, got:\n%s", networks)
	}
	for _, unwanted := range []string{"volumes:", "/data", "SYS_ADMIN", "runtime:", "profiles:", "privileged", "ports:"} {
		if strings.Contains(service, unwanted) {
			t.Fatalf("sandbox service must not contain %q", unwanted)
		}
	}
	if !strings.Contains(compose, "\n  sandbox:\n    internal: true") {
		t.Fatal("the sandbox network must be internal (no egress)")
	}
	loom := composeService(t, compose, "loom")
	for _, want := range []string{
		"- sandbox",
		`BACKEND_SANDBOX_URL: "http://sandbox:8070"`,
	} {
		if !strings.Contains(loom, want) {
			t.Fatalf("loom service missing %q", want)
		}
	}
	// loom must boot even when the sidecar does not.
	if strings.Contains(loom, "      sandbox:\n        condition") {
		t.Fatal("loom must not depend on the sandbox service")
	}
}

// Every service's data is a host dir, backed up with the host: a named
// volume sits outside the backups. The sidecars' dirs are not under ./data,
// which loom mounts: loom must never read their tokens.
func TestProductionComposeHostDirsOnly(t *testing.T) {
	compose := readRepoFile(t, "../../../compose.yaml")
	if strings.Contains(compose, "\nvolumes:") {
		t.Fatal("production compose declares named volumes: use host dirs")
	}
	for svc, want := range map[string]string{"tunewire": "- ./tunewire-data:/data", "strava": "- ./strava-data:/data"} {
		if s := composeService(t, compose, svc); !strings.Contains(s, want) || strings.Contains(s, "./data/") {
			t.Errorf("%s must mount %q, outside ./data", svc, want)
		}
	}
	if loom := composeService(t, compose, "loom"); strings.Contains(loom, "tunewire-data") || strings.Contains(loom, "strava-data") {
		t.Error("loom mounts a sidecar's dir: it would read every user's tokens")
	}
}

// tunewire holds one person's Apple Music token: reachable from loom only
// (no Traefik, no ports), and loom boots without it.
func TestProductionComposeTunewire(t *testing.T) {
	compose := readRepoFile(t, "../../../compose.yaml")
	service := composeService(t, compose, "tunewire")
	networks := service[strings.Index(service, "\n    networks:"):]
	networks = networks[:strings.Index(networks, "\n    labels:")]
	if strings.TrimSpace(networks) != "networks:\n      - loom" {
		t.Fatalf("tunewire must join only the loom network, got:\n%s", networks)
	}
	for _, unwanted := range []string{"ports:", "privileged", "cap_add", "traefik.http"} {
		if strings.Contains(service, unwanted) {
			t.Fatalf("tunewire service must not contain %q", unwanted)
		}
	}
	if strings.Contains(composeService(t, compose, "loom"), "      tunewire:\n        condition") {
		t.Fatal("loom must not depend on the tunewire service")
	}
}

// The Go sidecars ship as one image (one build, one scan, one signature per
// release) and still run as one container each: their own secrets, volume,
// memory limit and network. The service picks its binary by command, so a
// sidecar left out of sidecars/Containerfile would not start.
func TestGoSidecarsShareOneImage(t *testing.T) {
	entries, err := os.ReadDir("../")
	if err != nil {
		t.Fatalf("read cmd: %v", err)
	}
	// Commands with an image of their own: loom is the app, the sandbox needs
	// CPython and root. A new command that is no sidecar goes here too.
	ownImage := map[string]bool{"loom": true, "loom-sandbox": true}
	var sidecars []string
	for _, e := range entries {
		if e.IsDir() && strings.HasPrefix(e.Name(), "loom") && !ownImage[e.Name()] {
			sidecars = append(sidecars, strings.TrimPrefix(e.Name(), "loom-"))
		}
	}
	if len(sidecars) < 6 {
		t.Fatalf("cmd scan found only %v", sidecars)
	}

	// Only the go build's own package list counts, not a COPY or a comment.
	build := regexp.MustCompile(`(?s)go build .*?&& mkdir`).FindString(readRepoFile(t, "../../../sidecars/Containerfile"))
	if build == "" {
		t.Fatal("sidecars/Containerfile has no go build ... && mkdir step")
	}
	prod := readRepoFile(t, "../../../compose.yaml")
	dev := readRepoFile(t, "../../../compose.dev.yaml")
	for _, name := range sidecars {
		if !regexp.MustCompile(`\s\./cmd/loom-` + regexp.QuoteMeta(name) + `\s`).MatchString(build) {
			t.Errorf("sidecars/Containerfile's go build does not build loom-%s", name)
		}
		command := `command: ["/loom-` + name + `", "serve"]`
		if s := composeService(t, prod, name); !strings.Contains(s, "image: ghcr.io/trick77/loom-sidecars:latest") || !strings.Contains(s, command) {
			t.Errorf("compose.yaml %s must run %s from the sidecars image", name, command)
		}
		if s := composeService(t, dev, name); !strings.Contains(s, "\n    <<: *sidecar-image\n") || !strings.Contains(s, command) {
			t.Errorf("compose.dev.yaml %s must merge *sidecar-image and run %s", name, command)
		}
	}
}

func readRepoFile(t *testing.T, path string) string {
	t.Helper()
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read %s: %v", path, err)
	}
	return string(data)
}

// A runaway in any one container must not take the host down: every
// production service carries a memory ceiling, so a new sidecar cannot ship
// without one.
func TestProductionComposeLimitsEveryServiceMemory(t *testing.T) {
	services, names := composeServices(t, readRepoFile(t, "../../../compose.yaml"))
	for _, want := range []string{"loom", "tika", "sandbox"} {
		if !slices.Contains(names, want) {
			t.Fatalf("service scan missed %s, found %v", want, names)
		}
	}
	limit := regexp.MustCompile(`(?m)^    mem_limit: "?(\d+)([kKmMgG])?[bB]?"?\s*(#.*)?$`)
	goLimit := regexp.MustCompile(`(?m)^      GOMEMLIMIT: "?(\d+)(KiB|MiB|GiB)"?\s*(#.*)?$`)
	for _, name := range names {
		service := composeService(t, services, name)
		m := limit.FindStringSubmatch(service)
		if m == nil {
			t.Errorf("%s service has no mem_limit", name)
			continue
		}
		// The Go GC's soft limit must sit below the hard one, or it never acts.
		if g := goLimit.FindStringSubmatch(service); g != nil && byteSize(t, g[1], g[2]) >= byteSize(t, m[1], m[2]) {
			t.Errorf("%s GOMEMLIMIT %s%s is not below mem_limit %s%s", name, g[1], g[2], m[1], m[2])
		}
	}
}

// composeServices returns the top-level services: section (newline-led, so
// composeService finds its first entry) and the service keys in it.
func composeServices(t *testing.T, compose string) (string, []string) {
	t.Helper()
	_, rest, ok := strings.Cut("\n"+compose, "\nservices:\n")
	if !ok {
		t.Fatal("compose.yaml has no services section")
	}
	key := regexp.MustCompile(`^  ([A-Za-z0-9_.-]+):(\s+&\S+)?\s*(#.*)?$`)
	var names, lines []string
	for _, line := range strings.Split(rest, "\n") {
		// The next top-level key ends the section.
		if line != "" && !strings.HasPrefix(line, " ") && !strings.HasPrefix(line, "#") {
			break
		}
		lines = append(lines, line)
		if m := key.FindStringSubmatch(line); m != nil {
			names = append(names, m[1])
		}
	}
	return "\n" + strings.Join(lines, "\n"), names
}

// byteSize turns a compose or Go size (number plus unit) into bytes.
func byteSize(t *testing.T, n, unit string) int64 {
	t.Helper()
	v, err := strconv.ParseInt(n, 10, 64)
	if err != nil {
		t.Fatalf("size %q: %v", n, err)
	}
	switch strings.ToLower(unit) {
	case "k", "kib":
		return v << 10
	case "m", "mib":
		return v << 20
	case "g", "gib":
		return v << 30
	}
	return v
}

func composeService(t *testing.T, compose, name string) string {
	t.Helper()
	start := strings.Index(compose, "\n  "+name+":")
	if start < 0 {
		t.Fatalf("compose.yaml missing %s service", name)
	}
	rest := compose[start+1:]
	lines := strings.Split(rest, "\n")
	for i := 1; i < len(lines); i++ {
		line := lines[i]
		// The next key at service depth, trailing comment or anchor or not.
		if strings.HasPrefix(line, "  ") && !strings.HasPrefix(line, "   ") && !strings.HasPrefix(line, "  #") && strings.Contains(line, ":") {
			return strings.Join(lines[:i], "\n")
		}
	}
	return rest
}
