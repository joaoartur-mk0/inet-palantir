package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"

	"github.com/gin-gonic/gin"

	"github.com/joaoartur-mk0/inet-palantir/internal/fakes"
)

// runFakeserver sobe os simuladores de Netdisco e LibreNMS do ambiente local.
// Nunca é usado em produção.
func runFakeserver(ctx context.Context, args []string, stdout io.Writer) error {
	fs := newFlagSet("fakeserver", stdout)
	netdisco := fs.String("netdisco", ":9000", "endereço do Netdisco falso")
	librenms := fs.String("librenms", ":9001", "endereço do LibreNMS falso")
	fixtures := fs.String("fixtures", "testdata", "diretório com os fixtures netdisco/ e librenms/")
	if err := parseFlags(fs, args); err != nil {
		return err
	}
	if _, err := os.Stat(*fixtures); err != nil {
		return fmt.Errorf("fixtures: %w", err)
	}
	fixturesFS := os.DirFS(*fixtures)
	log := newLogger(stdout, "local").With("component", "fakeserver")
	gin.SetMode(gin.ReleaseMode)

	servers := []struct {
		name, addr string
		handler    http.Handler
	}{
		{"netdisco", *netdisco, fakes.NewNetdisco(fixturesFS)},
		{"librenms", *librenms, fakes.NewLibreNMS(fixturesFS)},
	}

	errCh := make(chan error, len(servers))
	var running []*http.Server
	for _, s := range servers {
		var lc net.ListenConfig
		ln, err := lc.Listen(ctx, "tcp", s.addr)
		if err != nil {
			for _, r := range running {
				_ = r.Close()
			}
			return fmt.Errorf("escutar %s em %s: %w", s.name, s.addr, err)
		}
		srv := &http.Server{Handler: s.handler, ReadHeaderTimeout: readHeaderTimeout}
		running = append(running, srv)
		go func() { errCh <- srv.Serve(ln) }()
		log.InfoContext(ctx, "fake no ar", "fake", s.name, "listen", ln.Addr().String())
	}

	var err error
	select {
	case <-ctx.Done():
	case err = <-errCh:
	}
	sctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), shutdownTimeout)
	defer cancel()
	for _, srv := range running {
		err = errors.Join(err, srv.Shutdown(sctx))
	}
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
