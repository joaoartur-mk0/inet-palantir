package confstore

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/netip"
	"slices"
	"strconv"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/secretbox"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// Tipos de credencial de um device (coluna device_credentials.kind).
const (
	CredSNMP     = "snmp"
	CredSSH      = "ssh"
	CredTelnet   = "telnet"
	CredRouterOS = "routeros"
)

// CredentialKinds são os tipos aceitos, na ordem em que o portal os mostra.
var CredentialKinds = []string{CredSNMP, CredSSH, CredTelnet, CredRouterOS}

// ErrCredentialMissing é a gravação de uma credencial nova sem o segredo:
// a comunidade SNMP ou a senha só podem ficar em branco quando o device já
// tem um valor guardado (que então é mantido).
var ErrCredentialMissing = errors.New("credencial sem o segredo")

// DeviceCredentials guarda as credenciais de cada device do cadastro, cada
// tipo numa linha cifrada com a chave mestra (ADR 0010, R10). O dado
// autenticado é "device:<id>:<tipo>", então um valor copiado para outro
// device ou outro tipo não abre. Nenhum método devolve o segredo a quem
// mostra dados (portal, API): só Get e All, usados pelo provisionamento.
type DeviceCredentials struct {
	Pool *pgxpool.Pool
	Key  *secretbox.Key
}

// CredentialSummary é o que o portal pode mostrar de uma credencial: o
// tipo, o usuário ou a versão SNMP e quem a trocou. Nunca o segredo.
type CredentialSummary struct {
	Kind      string
	Username  string
	Version   string
	UpdatedBy string
	UpdatedAt time.Time
}

// credWire é o conteúdo cifrado de uma linha. Não usa config.Secret, que
// se recusa a sair em texto, e só existe dentro deste arquivo.
type credWire struct {
	Version   string `json:"version,omitempty"`
	Community string `json:"community,omitempty"`
	User      string `json:"user,omitempty"`
	Password  string `json:"password,omitempty"`
	Transport string `json:"transport,omitempty"`
}

func credName(id int64, kind string) string {
	return "device:" + strconv.FormatInt(id, 10) + ":" + kind
}

// split separa o perfil nas linhas que ele preenche.
func split(p config.CredentialProfile) map[string]credWire {
	out := map[string]credWire{}
	if p.SNMP != nil {
		out[CredSNMP] = credWire{Version: p.SNMP.Version, Community: p.SNMP.Community.Reveal()}
	}
	if p.SSH != nil {
		out[CredSSH] = credWire{User: p.SSH.User, Password: p.SSH.Password.Reveal()}
	}
	if p.Telnet != nil {
		out[CredTelnet] = credWire{User: p.Telnet.User, Password: p.Telnet.Password.Reveal()}
	}
	if p.RouterOS != nil {
		out[CredRouterOS] = credWire{User: p.RouterOS.User, Password: p.RouterOS.Password.Reveal(), Transport: p.RouterOS.Transport}
	}
	return out
}

// put junta uma linha decifrada ao perfil.
func put(p *config.CredentialProfile, kind string, w credWire) {
	switch kind {
	case CredSNMP:
		p.SNMP = &config.SNMPCredential{Version: w.Version, Community: config.NewSecret(w.Community)}
	case CredSSH:
		p.SSH = &config.SSHCredential{User: w.User, Password: config.NewSecret(w.Password)}
	case CredTelnet:
		p.Telnet = &config.TelnetCredential{User: w.User, Password: config.NewSecret(w.Password)}
	case CredRouterOS:
		p.RouterOS = &config.RouterOSCredential{User: w.User, Password: config.NewSecret(w.Password), Transport: w.Transport}
	}
}

// secretOf é o campo secreto da linha.
func (w credWire) secretOf(kind string) string {
	if kind == CredSNMP {
		return w.Community
	}
	return w.Password
}

func (w *credWire) setSecret(kind, v string) {
	if kind == CredSNMP {
		w.Community = v
		return
	}
	w.Password = v
}

func (w credWire) display() (username, version *string) {
	if w.User != "" {
		username = &w.User
	}
	if w.Version != "" {
		version = &w.Version
	}
	return username, version
}

// open decifra uma linha. A falha cita o device, o tipo e o key_id, nunca
// o conteúdo.
func open(k *secretbox.Key, r store.DeviceCredential) (credWire, error) {
	var w credWire
	raw, err := k.Open(credName(r.DeviceID, r.Kind), r.Nonce, r.Ciphertext)
	if err != nil {
		return w, fmt.Errorf("credencial %s do device %d (chave %s, atual %s): %w", r.Kind, r.DeviceID, r.KeyID, k.ID(), err)
	}
	if err := json.Unmarshal(raw, &w); err != nil {
		return w, fmt.Errorf("credencial %s do device %d ilegível", r.Kind, r.DeviceID)
	}
	return w, nil
}

// seal cifra e grava uma linha, com o histórico (sem o valor).
func seal(ctx context.Context, q *store.Queries, k *secretbox.Key, id int64, kind string, w credWire, revision int64, user, action string) error {
	raw, err := json.Marshal(w) // #nosec G117 -- vai direto para a cifra (Seal), nunca para log ou API
	if err != nil {
		return fmt.Errorf("credencial %s do device %d: %w", kind, id, err)
	}
	name := credName(id, kind)
	nonce, ct, err := k.Seal(name, raw)
	if err != nil {
		return err
	}
	username, version := w.display()
	if err := q.UpsertDeviceCredential(ctx, store.UpsertDeviceCredentialParams{DeviceID: id, Kind: kind, Username: username,
		Version: version, KeyID: k.ID(), Nonce: nonce, Ciphertext: ct, Revision: revision, UserName: user}); err != nil {
		return fmt.Errorf("gravar credencial %s do device %d: %w", kind, id, err)
	}
	if err := q.InsertSecretHistory(ctx, store.InsertSecretHistoryParams{Name: name, Action: action, KeyID: k.ID(), UserName: user}); err != nil {
		return fmt.Errorf("histórico da credencial %s do device %d: %w", kind, id, err)
	}
	return nil
}

// Get devolve as credenciais do device, decifradas. Sem nenhuma, devolve
// um perfil vazio.
func (d DeviceCredentials) Get(ctx context.Context, id int64) (config.CredentialProfile, error) {
	var p config.CredentialProfile
	rows, err := store.New(d.Pool).ListDeviceCredentials(ctx, id)
	if err != nil {
		return p, fmt.Errorf("ler credenciais do device %d: %w", id, err)
	}
	for _, r := range rows {
		w, err := open(d.Key, r)
		if err != nil {
			return p, err
		}
		put(&p, r.Kind, w)
	}
	return p, nil
}

// All devolve as credenciais de todos os devices, por id do cadastro.
func (d DeviceCredentials) All(ctx context.Context) (map[int64]config.CredentialProfile, error) {
	rows, err := store.New(d.Pool).ListAllDeviceCredentials(ctx)
	if err != nil {
		return nil, fmt.Errorf("ler credenciais dos devices: %w", err)
	}
	out := map[int64]config.CredentialProfile{}
	for _, r := range rows {
		w, err := open(d.Key, r)
		if err != nil {
			return nil, err
		}
		p := out[r.DeviceID]
		put(&p, r.Kind, w)
		out[r.DeviceID] = p
	}
	return out, nil
}

// Summary devolve o que o portal pode mostrar das credenciais do device,
// sem decifrar nada.
func (d DeviceCredentials) Summary(ctx context.Context, id int64) ([]CredentialSummary, error) {
	rows, err := store.New(d.Pool).ListDeviceCredentials(ctx, id)
	if err != nil {
		return nil, fmt.Errorf("ler credenciais do device %d: %w", id, err)
	}
	out := make([]CredentialSummary, 0, len(rows))
	for _, r := range rows {
		out = append(out, CredentialSummary{Kind: r.Kind, Username: deref(r.Username), Version: deref(r.Version),
			UpdatedBy: r.UpdatedBy, UpdatedAt: r.UpdatedAt.Time})
	}
	return out, nil
}

func deref(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

// Save grava os tipos que o perfil preenche; os que ele deixa nil não
// mudam. Um segredo em branco mantém o valor guardado (o portal nunca o
// mostra, então editar o usuário não exige redigitar a senha); sem valor
// guardado, é ErrCredentialMissing e nada é gravado.
func (d DeviceCredentials) Save(ctx context.Context, id int64, p config.CredentialProfile, user string) error {
	in := split(p)
	if len(in) == 0 {
		return nil
	}
	return pgx.BeginFunc(ctx, d.Pool, func(tx pgx.Tx) error {
		q := store.New(tx)
		if err := q.LockDeviceCredentials(ctx); err != nil {
			return fmt.Errorf("travar credenciais: %w", err)
		}
		cur, err := q.ListDeviceCredentials(ctx, id)
		if err != nil {
			return fmt.Errorf("ler credenciais do device %d: %w", id, err)
		}
		for _, kind := range CredentialKinds {
			w, ok := in[kind]
			if !ok {
				continue
			}
			i := slices.IndexFunc(cur, func(r store.DeviceCredential) bool { return r.Kind == kind })
			revision := int64(1)
			returning := false
			if i >= 0 {
				old, err := open(d.Key, cur[i])
				if err != nil {
					return err
				}
				if w.secretOf(kind) == "" {
					w.setSecret(kind, old.secretOf(kind))
				}
				// A revisão só sobe com mudança de fato: regravar o mesmo
				// valor não faz o LibreNMS recadastrar o device.
				revision = cur[i].Revision
				if w != old {
					revision++
				}
			} else if w.secretOf(kind) == "" {
				return fmt.Errorf("%w: %s do device %d", ErrCredentialMissing, kind, id)
			} else if kind == CredSNMP {
				// Tirada e posta de novo: a linha nova não sabe com que
				// community o device ficou no LibreNMS.
				if returning, err = q.DeviceCredentialWasRemoved(ctx, credName(id, kind)); err != nil {
					return fmt.Errorf("histórico da credencial %s do device %d: %w", kind, id, err)
				}
			}
			if err := seal(ctx, q, d.Key, id, kind, w, revision, user, SecretSet); err != nil {
				return err
			}
			if returning {
				if err := q.SetLibreNMSRevisionUnknown(ctx, store.SetLibreNMSRevisionUnknownParams{DeviceID: id, Kind: kind}); err != nil {
					return fmt.Errorf("credencial %s do device %d: %w", kind, id, err)
				}
			}
		}
		return nil
	})
}

// Remove apaga um tipo de credencial do device.
func (d DeviceCredentials) Remove(ctx context.Context, id int64, kind, user string) error {
	return pgx.BeginFunc(ctx, d.Pool, func(tx pgx.Tx) error {
		q := store.New(tx)
		if err := q.LockDeviceCredentials(ctx); err != nil {
			return fmt.Errorf("travar credenciais: %w", err)
		}
		n, err := q.DeleteDeviceCredential(ctx, store.DeleteDeviceCredentialParams{DeviceID: id, Kind: kind})
		if err != nil || n == 0 {
			return err
		}
		return q.InsertSecretHistory(ctx, store.InsertSecretHistoryParams{Name: credName(id, kind), Action: SecretRemove, KeyID: d.Key.ID(), UserName: user})
	})
}

// RemoveAll apaga todas as credenciais do device (exclusão pelo portal).
func (d DeviceCredentials) RemoveAll(ctx context.Context, id int64, user string) error {
	return pgx.BeginFunc(ctx, d.Pool, func(tx pgx.Tx) error {
		q := store.New(tx)
		if err := q.LockDeviceCredentials(ctx); err != nil {
			return fmt.Errorf("travar credenciais: %w", err)
		}
		cur, err := q.ListDeviceCredentials(ctx, id)
		if err != nil {
			return fmt.Errorf("ler credenciais do device %d: %w", id, err)
		}
		if _, err := q.DeleteDeviceCredentials(ctx, id); err != nil {
			return fmt.Errorf("apagar credenciais do device %d: %w", id, err)
		}
		for _, r := range cur {
			if err := q.InsertSecretHistory(ctx, store.InsertSecretHistoryParams{Name: credName(id, r.Kind), Action: SecretRemove, KeyID: d.Key.ID(), UserName: user}); err != nil {
				return err
			}
		}
		return nil
	})
}

// CopyResult é o resultado da cópia dos perfis antigos para os devices.
type CopyResult struct {
	// Copied é quantos devices receberam credenciais.
	Copied int
	// Missing são os devices cujo perfil não existe mais: id → perfil. O
	// cadastro continua apontando para ele, para a próxima cópia.
	Missing map[int64]string
}

// CopyProfiles copia, uma vez, cada perfil de credenciais (antes da ADR
// 0010) para os devices do cadastro que o usam, e limpa a referência ao
// perfil. Um tipo que o device já tem não é sobrescrito. Idempotente:
// numa segunda chamada não há mais device com perfil.
func (d DeviceCredentials) CopyProfiles(ctx context.Context, profiles map[string]config.CredentialProfile, user string) (CopyResult, error) {
	res := CopyResult{Missing: map[int64]string{}}
	err := pgx.BeginFunc(ctx, d.Pool, func(tx pgx.Tx) error {
		q := store.New(tx)
		if err := q.LockDeviceCredentials(ctx); err != nil {
			return fmt.Errorf("travar credenciais: %w", err)
		}
		devs, err := q.ListDevicesWithProfile(ctx)
		if err != nil {
			return fmt.Errorf("ler cadastros com perfil: %w", err)
		}
		for _, dev := range devs {
			name := deref(dev.CredentialProfile)
			prof, ok := profiles[name]
			if !ok {
				res.Missing[dev.ID] = name
				continue
			}
			cur, err := q.ListDeviceCredentials(ctx, dev.ID)
			if err != nil {
				return fmt.Errorf("ler credenciais do device %d: %w", dev.ID, err)
			}
			copied := false
			for kind, w := range split(prof) {
				if slices.ContainsFunc(cur, func(r store.DeviceCredential) bool { return r.Kind == kind }) || w.secretOf(kind) == "" {
					continue
				}
				if err := seal(ctx, q, d.Key, dev.ID, kind, w, 1, user, SecretSet); err != nil {
					return err
				}
				copied = true
			}
			if err := q.ClearPortalDeviceProfile(ctx, dev.ID); err != nil {
				return fmt.Errorf("limpar perfil do device %d: %w", dev.ID, err)
			}
			if copied {
				res.Copied++
			}
		}
		return nil
	})
	return res, err
}

// rotateDeviceCredentials recifra todas as credenciais com next, dentro da
// transação da rotação da chave mestra.
func rotateDeviceCredentials(ctx context.Context, q *store.Queries, cur, next *secretbox.Key, user string) (int, error) {
	rows, err := q.ListAllDeviceCredentials(ctx)
	if err != nil {
		return 0, fmt.Errorf("ler credenciais dos devices: %w", err)
	}
	for _, r := range rows {
		w, err := open(cur, r)
		if err != nil {
			return 0, err
		}
		if err := seal(ctx, q, next, r.DeviceID, r.Kind, w, r.Revision, user, SecretRotate); err != nil {
			return 0, err
		}
	}
	return len(rows), nil
}

// DeviceSNMP é a credencial SNMP do device com a revisão dela e a revisão
// com que o device está no LibreNMS (0: nenhuma registrada).
type DeviceSNMP struct {
	Cred             config.SNMPCredential
	Revision         int64
	LibreNMSRevision int64
}

// SNMP devolve a credencial SNMP do device do cadastro ligado ao device
// netboxID do NetBox, decifrada, para o provisionamento (R7). nil: o device
// não está no cadastro ativo ou não tem SNMP.
func (d DeviceCredentials) SNMP(ctx context.Context, netboxID int) (*DeviceSNMP, error) {
	if netboxID < 1 || netboxID > math.MaxInt32 {
		return nil, nil
	}
	id := int32(netboxID)
	rows, err := store.New(d.Pool).GetDeviceCredentialByNetBoxID(ctx, store.GetDeviceCredentialByNetBoxIDParams{NetboxID: &id, Kind: CredSNMP})
	if err != nil {
		return nil, fmt.Errorf("ler credencial snmp do device %d do netbox: %w", netboxID, err)
	}
	if len(rows) == 0 {
		return nil, nil
	}
	if len(rows) > 1 {
		return nil, fmt.Errorf("device %d do netbox está em %d cadastros ativos", netboxID, len(rows))
	}
	w, err := open(d.Key, rows[0])
	if err != nil {
		return nil, err
	}
	var p config.CredentialProfile
	put(&p, CredSNMP, w)
	out := &DeviceSNMP{Cred: *p.SNMP, Revision: rows[0].Revision}
	if rows[0].LibrenmsRevision != nil {
		out.LibreNMSRevision = *rows[0].LibrenmsRevision
	}
	return out, nil
}

// MarkLibreNMS registra que o device netboxID está no LibreNMS com a
// revisão revision da SNMP. Se a credencial mudou nesse meio-tempo (outra
// revisão), nada é gravado e a diferença aparece no próximo ciclo.
func (d DeviceCredentials) MarkLibreNMS(ctx context.Context, netboxID int, revision int64) error {
	if netboxID < 1 || netboxID > math.MaxInt32 {
		return nil
	}
	id := int32(netboxID)
	if _, err := store.New(d.Pool).SetLibreNMSRevision(ctx, store.SetLibreNMSRevisionParams{NetboxID: &id, Revision: &revision}); err != nil {
		return fmt.Errorf("registrar a credencial do device %d no librenms: %w", netboxID, err)
	}
	return nil
}

// DeviceCommunity é a community SNMP de um device do cadastro, para o
// device_auth do Netdisco (ADR 0011).
type DeviceCommunity struct {
	DeviceID  int64
	IP        netip.Addr
	Version   string
	Community config.Secret
	Revision  int64
}

// Communities devolve a SNMP decifrada dos devices do cadastro ativos e
// com Monitorar, por id do cadastro. O valor só vai para o deployment.yml
// do Netdisco (exceção da R10).
func (d DeviceCredentials) Communities(ctx context.Context) ([]DeviceCommunity, error) {
	rows, err := store.New(d.Pool).NetdiscoAuthDesired(ctx)
	if err != nil {
		return nil, fmt.Errorf("ler as credenciais snmp do cadastro: %w", err)
	}
	out := make([]DeviceCommunity, 0, len(rows))
	for _, r := range rows {
		w, err := open(d.Key, store.DeviceCredential{DeviceID: r.DeviceID, Kind: r.Kind, Username: r.Username, Version: r.Version,
			KeyID: r.KeyID, Nonce: r.Nonce, Ciphertext: r.Ciphertext, Revision: r.Revision})
		if err != nil {
			return nil, err
		}
		out = append(out, DeviceCommunity{DeviceID: r.DeviceID, IP: r.MgmtIp, Version: w.Version,
			Community: config.NewSecret(w.Community), Revision: r.Revision})
	}
	return out, nil
}
