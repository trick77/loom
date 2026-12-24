// Command loom-sandbox runs untrusted Python for loom's run_python tool.
//
// It is the only process in the sandbox container, a plain Docker (runc)
// container with nothing installed on the host. `serve` takes jobs over HTTP;
// each job runs as a re-exec of this binary (`exec-child`) that drops to an
// unprivileged slot uid in its own directory, sets rlimits and a seccomp
// filter (one process, no network sockets, no anonymous memory files), and
// then becomes the Python interpreter.
package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"time"

	"github.com/trick77/ship/kit/logging"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: loom-sandbox serve|healthcheck")
		os.Exit(2)
	}
	var err error
	switch os.Args[1] {
	case "serve":
		// Only the service logs: exec-child's stderr is the job's own output.
		if _, err = logging.Setup(logging.Options{Format: logging.ECS, Service: "loom-sandbox"}); err == nil {
			err = serve()
		}
		if err != nil {
			slog.Error("fatal", logging.Err(err))
			os.Exit(1)
		}
	case "healthcheck":
		err = healthcheck(envOr("SANDBOX_ADDR", defaultAddr), os.Getenv("SANDBOX_TOKEN"))
	case childCommand:
		// Started by the executor for one job; on success it becomes the
		// interpreter and never returns.
		err = execChild(os.Args[2:])
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "loom-sandbox:", err)
		os.Exit(1)
	}
}

func serve() error {
	cfg, err := loadConfig(os.Getenv)
	if err != nil {
		return err
	}
	if cfg.token == "" {
		slog.Info("SANDBOX_TOKEN not set: any client on the sandbox network may run jobs")
	}
	exec, err := newExecutor(cfg)
	if err != nil {
		return err
	}
	srv := &http.Server{
		Addr:              cfg.addr,
		Handler:           newServer(cfg, exec),
		ReadHeaderTimeout: 10 * time.Second,
	}
	ln, err := net.Listen("tcp", cfg.addr)
	if err != nil {
		return err
	}
	slog.Info("started", "addr", cfg.addr, "slots", cfg.slots)
	return srv.Serve(ln)
}

func healthcheck(addr, token string) error {
	host := addr
	if len(host) > 0 && host[0] == ':' {
		host = "127.0.0.1" + host
	}
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, "http://"+host+"/healthz", nil)
	if err != nil {
		return err
	}
	if token != "" {
		req.Header.Set("X-Sandbox-Token", token)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("healthz returned %d", resp.StatusCode)
	}
	return nil
}
