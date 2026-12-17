package confstore_test

import (
	"context"
	"fmt"
	"net/netip"
	"testing"

	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/confstore"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

func novoCadastro(ctx context.Context, t *testing.T, pool *pgxpool.Pool, ip, profile string) int64 {
	t.Helper()
	p := &profile
	if profile == "" {
		p = nil
	}
	d, err := store.New(pool).CreatePortalDevice(ctx, store.CreatePortalDeviceParams{MgmtIp: netip.MustParseAddr(ip),
		CredentialProfile: p, Monitored: true, UserName: "chefe"})
	require.NoError(t, err)
	return d.ID
}

// dumpCredentials devolve tudo o que device_credentials e o histórico
// guardam, em bytes.
func dumpCredentials(ctx context.Context, t *testing.T, pool *pgxpool.Pool) []byte {
	t.Helper()
	var b []byte
	require.NoError(t, pool.QueryRow(ctx, `SELECT coalesce(string_agg(kind || coalesce(username, '') || coalesce(version, '') || key_id ||
		encode(nonce, 'escape') || encode(ciphertext, 'escape') || updated_by, ''), '')::bytea FROM device_credentials`).Scan(&b))
	return append(b, dumpSecrets(ctx, t, pool)...)
}

func perfilCompleto(suffix string) config.CredentialProfile {
	return config.CredentialProfile{
		SNMP:     &config.SNMPCredential{Version: "v2c", Community: config.NewSecret(sentinela + "-snmp" + suffix)},
		SSH:      &config.SSHCredential{User: "leitura", Password: config.NewSecret(sentinela + "-ssh" + suffix)},
		Telnet:   &config.TelnetCredential{User: "leitura", Password: config.NewSecret(sentinela + "-telnet" + suffix)},
		RouterOS: &config.RouterOSCredential{User: "api", Password: config.NewSecret(sentinela + "-ros" + suffix), Transport: "api-ssl"},
	}
}

func TestR10_CredencialDoDeviceCifrada(t *testing.T) {
	ctx, pool := novoBanco(t)
	creds := confstore.DeviceCredentials{Pool: pool, Key: chave(t)}
	a := novoCadastro(ctx, t, pool, "192.0.2.1", "")
	b := novoCadastro(ctx, t, pool, "192.0.2.2", "")

	require.NoError(t, creds.Save(ctx, a, perfilCompleto("-a"), "chefe"))
	require.NoError(t, creds.Save(ctx, b, perfilCompleto("-b"), "chefe"))
	assert.NotContains(t, string(dumpCredentials(ctx, t, pool)), sentinela, "nenhum segredo em claro no banco")

	got, err := creds.Get(ctx, a)
	require.NoError(t, err)
	assert.Equal(t, sentinela+"-snmp-a", got.SNMP.Community.Reveal())
	assert.Equal(t, "v2c", got.SNMP.Version)
	assert.Equal(t, sentinela+"-ssh-a", got.SSH.Password.Reveal())
	assert.Equal(t, sentinela+"-telnet-a", got.Telnet.Password.Reveal())
	assert.Equal(t, "api-ssl", got.RouterOS.Transport)

	all, err := creds.All(ctx)
	require.NoError(t, err)
	assert.Equal(t, sentinela+"-snmp-b", all[b].SNMP.Community.Reveal())

	// Valor copiado de um device para outro não abre (dado autenticado).
	_, err = pool.Exec(ctx, `UPDATE device_credentials d SET nonce = s.nonce, ciphertext = s.ciphertext
		FROM device_credentials s WHERE d.device_id = $1 AND s.device_id = $2 AND d.kind = 'snmp' AND s.kind = 'snmp'`, b, a)
	require.NoError(t, err)
	_, err = creds.Get(ctx, b)
	require.Error(t, err)
	assert.NotContains(t, err.Error(), sentinela)

	// Valor de um tipo copiado para outro tipo do mesmo device também não.
	_, err = pool.Exec(ctx, `UPDATE device_credentials d SET nonce = s.nonce, ciphertext = s.ciphertext
		FROM device_credentials s WHERE d.device_id = $1 AND s.device_id = $1 AND d.kind = 'telnet' AND s.kind = 'ssh'`, a)
	require.NoError(t, err)
	_, err = creds.Get(ctx, a)
	require.Error(t, err)

	// Outra chave não abre.
	_, err = confstore.DeviceCredentials{Pool: pool, Key: chave(t)}.All(ctx)
	require.Error(t, err)
}

func TestR10_CredencialNaoVoltaAoPortal(t *testing.T) {
	ctx, pool := novoBanco(t)
	creds := confstore.DeviceCredentials{Pool: pool, Key: chave(t)}
	id := novoCadastro(ctx, t, pool, "192.0.2.1", "")
	require.NoError(t, creds.Save(ctx, id, perfilCompleto(""), "chefe"))

	sum, err := creds.Summary(ctx, id)
	require.NoError(t, err)
	require.Len(t, sum, 4)
	snmp := sum[findKind(sum, confstore.CredSNMP)]
	assert.Equal(t, "v2c", snmp.Version)
	assert.Equal(t, "chefe", snmp.UpdatedBy)
	assert.Equal(t, "leitura", sum[findKind(sum, confstore.CredSSH)].Username)
	assert.NotContains(t, fmt.Sprintf("%+v", sum), sentinela, "o resumo do portal nunca carrega o segredo")

	// Segredo em branco mantém o guardado: trocar o usuário não exige a senha.
	require.NoError(t, creds.Save(ctx, id, config.CredentialProfile{SSH: &config.SSHCredential{User: "outro"}}, "chefe"))
	got, err := creds.Get(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, "outro", got.SSH.User)
	assert.Equal(t, sentinela+"-ssh", got.SSH.Password.Reveal())

	// Sem valor guardado, segredo em branco é erro e nada muda.
	other := novoCadastro(ctx, t, pool, "192.0.2.2", "")
	err = creds.Save(ctx, other, config.CredentialProfile{
		SNMP: &config.SNMPCredential{Version: "v2c", Community: config.NewSecret(sentinela)},
		SSH:  &config.SSHCredential{User: "x"},
	}, "chefe")
	require.ErrorIs(t, err, confstore.ErrCredentialMissing)
	sum, err = creds.Summary(ctx, other)
	require.NoError(t, err)
	assert.Empty(t, sum, "a gravação é tudo ou nada")
}

func findKind(sum []confstore.CredentialSummary, kind string) int {
	for i, s := range sum {
		if s.Kind == kind {
			return i
		}
	}
	return -1
}

func TestR3_CopiaDosPerfisUmaVez(t *testing.T) {
	ctx, pool := novoBanco(t)
	creds := confstore.DeviceCredentials{Pool: pool, Key: chave(t)}
	comPerfil := novoCadastro(ctx, t, pool, "192.0.2.1", "padrao-rb")
	jaTem := novoCadastro(ctx, t, pool, "192.0.2.2", "padrao-rb")
	sumiu := novoCadastro(ctx, t, pool, "192.0.2.3", "nao-existe")
	semPerfil := novoCadastro(ctx, t, pool, "192.0.2.4", "")
	require.NoError(t, creds.Save(ctx, jaTem, config.CredentialProfile{
		SNMP: &config.SNMPCredential{Version: "v3", Community: config.NewSecret("propria")}}, "chefe"))

	profiles := map[string]config.CredentialProfile{"padrao-rb": perfilCompleto("-perfil")}
	res, err := creds.CopyProfiles(ctx, profiles, "migracao")
	require.NoError(t, err)
	assert.Equal(t, 2, res.Copied)
	assert.Equal(t, map[int64]string{sumiu: "nao-existe"}, res.Missing)

	got, err := creds.Get(ctx, comPerfil)
	require.NoError(t, err)
	assert.Equal(t, sentinela+"-snmp-perfil", got.SNMP.Community.Reveal())
	got, err = creds.Get(ctx, jaTem)
	require.NoError(t, err)
	assert.Equal(t, "propria", got.SNMP.Community.Reveal(), "o que o device já tem não é sobrescrito")
	assert.Equal(t, sentinela+"-ssh-perfil", got.SSH.Password.Reveal())
	got, err = creds.Get(ctx, semPerfil)
	require.NoError(t, err)
	assert.Nil(t, got.SNMP)

	q := store.New(pool)
	row, err := q.GetPortalDevice(ctx, comPerfil)
	require.NoError(t, err)
	assert.Nil(t, row.CredentialProfile, "a referência ao perfil é limpa")
	row, err = q.GetPortalDevice(ctx, sumiu)
	require.NoError(t, err)
	assert.Equal(t, "nao-existe", *row.CredentialProfile, "perfil inexistente fica para a próxima cópia")

	before := dumpCredentials(ctx, t, pool)
	res, err = creds.CopyProfiles(ctx, profiles, "migracao")
	require.NoError(t, err)
	assert.Zero(t, res.Copied)
	assert.Equal(t, string(before), string(dumpCredentials(ctx, t, pool)), "segunda cópia não muda nada")
}

func TestR10_RotacaoRecifraCredenciaisDosDevices(t *testing.T) {
	ctx, pool := novoBanco(t)
	key := chave(t)
	creds := confstore.DeviceCredentials{Pool: pool, Key: key}
	id := novoCadastro(ctx, t, pool, "192.0.2.1", "")
	require.NoError(t, creds.Save(ctx, id, perfilCompleto(""), "chefe"))
	_, err := confstore.Secrets{Pool: pool, Key: key}.Save(ctx, []byte("netbox_token: \""+sentinela+"-nb\"\n"), "chefe")
	require.NoError(t, err)

	next := chave(t)
	n, err := confstore.Secrets{Pool: pool, Key: key}.Rotate(ctx, next, "chefe")
	require.NoError(t, err)
	assert.Equal(t, 5, n, "1 segredo e 4 credenciais")

	_, err = creds.Get(ctx, id)
	require.Error(t, err, "a chave antiga não abre mais")
	got, err := confstore.DeviceCredentials{Pool: pool, Key: next}.Get(ctx, id)
	require.NoError(t, err)
	assert.Equal(t, sentinela+"-ros", got.RouterOS.Password.Reveal())
}

func TestExclusaoApagaCredenciais(t *testing.T) {
	ctx, pool := novoBanco(t)
	creds := confstore.DeviceCredentials{Pool: pool, Key: chave(t)}
	id := novoCadastro(ctx, t, pool, "192.0.2.1", "")
	require.NoError(t, creds.Save(ctx, id, perfilCompleto(""), "chefe"))

	require.NoError(t, creds.Remove(ctx, id, confstore.CredTelnet, "chefe"))
	got, err := creds.Get(ctx, id)
	require.NoError(t, err)
	assert.Nil(t, got.Telnet)
	assert.NotNil(t, got.SNMP)

	require.NoError(t, creds.RemoveAll(ctx, id, "chefe"))
	sum, err := creds.Summary(ctx, id)
	require.NoError(t, err)
	assert.Empty(t, sum)
	var removed int
	require.NoError(t, pool.QueryRow(ctx, `SELECT count(*) FROM secrets_history WHERE action = 'remove' AND name LIKE 'device:%'`).Scan(&removed))
	assert.Equal(t, 4, removed)
}

func TestRevisaoSobeSoComMudancaDeFato(t *testing.T) {
	ctx, pool := novoBanco(t)
	key := chave(t)
	creds := confstore.DeviceCredentials{Pool: pool, Key: key}
	id := novoCadastro(ctx, t, pool, "192.0.2.1", "")
	_, err := pool.Exec(ctx, `UPDATE portal_devices SET netbox_id = 42 WHERE id = $1`, id)
	require.NoError(t, err)

	snmp := func(c string) config.CredentialProfile {
		return config.CredentialProfile{SNMP: &config.SNMPCredential{Version: "v2c", Community: config.NewSecret(c)}}
	}
	rev := func() *confstore.DeviceSNMP {
		t.Helper()
		got, err := creds.SNMP(ctx, 42)
		require.NoError(t, err)
		require.NotNil(t, got)
		return got
	}
	require.NoError(t, creds.Save(ctx, id, snmp(sentinela+"-1"), "chefe"))
	assert.Equal(t, int64(1), rev().Revision)
	assert.Zero(t, rev().LibreNMSRevision)

	require.NoError(t, creds.MarkLibreNMS(ctx, 42, 1))
	assert.Equal(t, int64(1), rev().LibreNMSRevision)

	// Regravar o mesmo valor (ou em branco, que mantém) não muda a revisão.
	require.NoError(t, creds.Save(ctx, id, snmp(sentinela+"-1"), "chefe"))
	require.NoError(t, creds.Save(ctx, id, config.CredentialProfile{SNMP: &config.SNMPCredential{Version: "v2c"}}, "chefe"))
	assert.Equal(t, int64(1), rev().Revision)

	// Valor novo sobe; a revisão do LibreNMS fica até o recadastro.
	require.NoError(t, creds.Save(ctx, id, snmp(sentinela+"-2"), "chefe"))
	got := rev()
	assert.Equal(t, int64(2), got.Revision)
	assert.Equal(t, int64(1), got.LibreNMSRevision)
	assert.Equal(t, sentinela+"-2", got.Cred.Community.Reveal())

	// Registro de uma revisão que já não é a atual não grava.
	require.NoError(t, creds.MarkLibreNMS(ctx, 42, 1))
	assert.Equal(t, int64(1), rev().LibreNMSRevision)

	// A rotação da chave mestra não muda a revisão.
	next := chave(t)
	_, err = confstore.Secrets{Pool: pool, Key: key}.Rotate(ctx, next, "chefe")
	require.NoError(t, err)
	got, err = confstore.DeviceCredentials{Pool: pool, Key: next}.SNMP(ctx, 42)
	require.NoError(t, err)
	assert.Equal(t, int64(2), got.Revision)

	// Device fora do cadastro: sem credencial.
	none, err := creds.SNMP(ctx, 99)
	require.NoError(t, err)
	assert.Nil(t, none)
}

// TestR8_SNMPTiradaEPostaDeNovoRecadastra: a SNMP que sai do device e volta
// com outra community não é adotada; o LibreNMS recadastra (R8, ADR 0010).
func TestR8_SNMPTiradaEPostaDeNovoRecadastra(t *testing.T) {
	ctx, pool := novoBanco(t)
	creds := confstore.DeviceCredentials{Pool: pool, Key: chave(t)}
	id := novoCadastro(ctx, t, pool, "192.0.2.1", "")
	_, err := pool.Exec(ctx, `UPDATE portal_devices SET netbox_id = 42 WHERE id = $1`, id)
	require.NoError(t, err)
	snmp := func(c string) config.CredentialProfile {
		return config.CredentialProfile{SNMP: &config.SNMPCredential{Version: "v2c", Community: config.NewSecret(c)}}
	}

	// A primeira SNMP do device é adotada (sem revisão do LibreNMS).
	require.NoError(t, creds.Save(ctx, id, snmp(sentinela+"-1"), "chefe"))
	got, err := creds.SNMP(ctx, 42)
	require.NoError(t, err)
	assert.Zero(t, got.LibreNMSRevision)
	require.NoError(t, creds.MarkLibreNMS(ctx, 42, got.Revision))

	require.NoError(t, creds.Remove(ctx, id, confstore.CredSNMP, "chefe"))
	require.NoError(t, creds.Save(ctx, id, snmp(sentinela+"-2"), "chefe"))
	got, err = creds.SNMP(ctx, 42)
	require.NoError(t, err)
	require.NotNil(t, got)
	assert.Equal(t, int64(-1), got.LibreNMSRevision, "a volta da SNMP não pode ser adotada")
	assert.NotEqual(t, got.Revision, got.LibreNMSRevision)

	// Depois do recadastro, a revisão do LibreNMS é a atual.
	require.NoError(t, creds.MarkLibreNMS(ctx, 42, got.Revision))
	got, err = creds.SNMP(ctx, 42)
	require.NoError(t, err)
	assert.Equal(t, got.Revision, got.LibreNMSRevision)
}
