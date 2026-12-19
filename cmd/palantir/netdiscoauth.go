package main

import (
	"context"
	"log/slog"
	"time"

	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/confstore"
	"github.com/joaoartur-mk0/inet-palantir/internal/jobs"
	"github.com/joaoartur-mk0/inet-palantir/internal/netdiscoauth"
	"github.com/joaoartur-mk0/inet-palantir/internal/provision"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// deviceAuthJob liga o netdisco_auth (M4.18, ADR 0011). A configuração
// (netdisco.device_auth e modes.provision) é relida a cada rodada:
// desligado, a rodada não faz nada. Sem as credenciais por device, não há
// o que gravar e o job nem é registrado.
func deviceAuthJob(live *liveConfig, pool *pgxpool.Pool, creds *confstore.DeviceCredentials, log *slog.Logger) *jobs.DeviceAuth {
	if creds == nil {
		return nil
	}
	dbs := netdiscoauth.DBStore{Pool: pool, Creds: *creds}
	log = log.With("component", "netdisco_auth")
	run := func(ctx context.Context) error {
		cfg := live.Refresh(ctx)
		da := cfg.Netdisco.DeviceAuth
		if !da.Enabled {
			return nil
		}
		host, err := netdiscoauth.NewHost(da)
		if err != nil {
			return err
		}
		s := &netdiscoauth.Syncer{Store: dbs, Remote: host, Pending: provision.StoreRecorder{Q: store.New(pool)},
			Mode: cfg.Modes.Provision, Target: da.Host + ":" + da.File, RestartInterval: da.RestartInterval, Log: log}
		res, err := s.Run(ctx)
		if len(res.SNMPv3) > 0 && !res.Skipped {
			log.WarnContext(ctx, "devices com snmp v3 ficam fora do device_auth (só community)", "cadastros", res.SNMPv3)
		}
		if len(res.Invalid) > 0 && !res.Skipped {
			log.WarnContext(ctx, "devices com community inválida ficam fora do device_auth (vazia, acima de 256 bytes ou com caractere de controle)", "cadastros", res.Invalid)
		}
		return err
	}
	// Três conexões no pior caso (ler, gravar, reiniciar), cada uma com o
	// prazo da configuração, que pode mudar sem reiniciar o serve: o prazo
	// do job cobre o maior aceito. Cada passo tem o próprio prazo (R12).
	return &jobs.DeviceAuth{Run: run, Every: jobs.DefaultDeviceAuthEvery, Timeout: deviceAuthJobTimeout}
}

// deviceAuthGate segura o discover até a entrada do device valer no
// device_auth (liveProvisioner a tira quando netdisco.device_auth está
// desligado).
func deviceAuthGate(pool *pgxpool.Pool, creds *confstore.DeviceCredentials) provision.DeviceAuthGate {
	if creds == nil {
		return nil
	}
	return netdiscoauth.DBStore{Pool: pool, Creds: *creds}
}

// deviceAuthJobTimeout é o prazo de uma rodada do netdisco_auth.
const deviceAuthJobTimeout = 4*config.MaxDeviceAuthTimeout + 30*time.Second
