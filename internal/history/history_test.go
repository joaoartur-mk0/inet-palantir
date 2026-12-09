package history

import (
	"context"
	"flag"
	"maps"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/vlanpath"
)

var update = flag.Bool("update", false, "regrava os arquivos-ouro")

func vid(v uint16) *uint16 { return &v }
func on(b bool) *bool      { return &b }

func cenario() Input {
	view := &model.View{
		Devices: []model.Device{
			{Name: "sw-centro-01", Role: "SW", Platform: "huawei-vrp", Vendor: "Huawei", Model: "S5735", Serial: "SN-SW", Version: "V200R022",
				MgmtIP: netip.MustParseAddr("10.0.0.2"), CredentialProfile: "perfil-secreto", Tags: []string{"monitorar"}},
			{Name: "rb-centro-01", Role: "RB", Platform: "routeros-v7", MgmtIP: netip.MustParseAddr("10.0.0.1")},
		},
		Interfaces: []model.Interface{
			{Device: "sw-centro-01", Name: "GigabitEthernet0/0/1", Description: "uplink RB", AdminUp: on(true), OperUp: on(true), SpeedMbps: 1000, IfIndex: 7,
				Mode: model.ModeTagged, NativeVLAN: vid(1), TaggedVLANs: []uint16{20, 10, 20}},
			{Device: "rb-centro-01", Name: "vlan10", Type: "vlan", Parent: "ether1"},
			{Device: "rb-centro-01", Name: "ether1", AdminUp: on(true), OperUp: on(false), MAC: "AA:BB:CC:00:00:01", MTU: 1500},
		},
		IPs: []model.IPAddr{
			{Device: "rb-centro-01", Interface: "vlan10", Address: netip.MustParsePrefix("192.0.2.1/24")},
		},
		Links: []model.Link{
			{A: model.IfRef{Device: "sw-centro-01", Interface: "GigabitEthernet0/0/1"}, B: model.IfRef{Device: "rb-centro-01", Interface: "ether1"},
				Source: model.LinkLLDP, BothSides: true, LastSeen: time.Now()},
		},
	}
	paths := []vlanpath.Path{
		{VLAN: 20, Status: vlanpath.StatusNoOrigin, Hops: []vlanpath.Hop{}, Unreached: []string{"sw-centro-01"}},
		{VLAN: 10, Name: "clientes", Status: vlanpath.StatusComplete,
			Origins: []model.VLANOrigin{{VLAN: 10, Device: "rb-centro-01", Interface: "vlan10", Kind: model.OriginGateway}},
			Hops:    []vlanpath.Hop{{Device: "sw-centro-01", InIf: "GigabitEthernet0/0/1", From: "rb-centro-01", OutIf: "ether1", Tagged: true}}},
	}
	return Input{View: view, Paths: paths,
		Names: map[string]string{"sw-centro-01": "SW-CENTRO-01", "rb-centro-01": "RB-CENTRO-01"},
		Sites: map[string]string{"SW-CENTRO-01": "pop-centro", "RB-CENTRO-01": "pop-centro"}}
}

func TestArvoreDoHistoricoArquivoOuro(t *testing.T) {
	s, err := Build(cenario())
	require.NoError(t, err)
	assert.Equal(t, []string{"devices/pop-centro/RB-CENTRO-01.yaml", "devices/pop-centro/SW-CENTRO-01.yaml", LinksFile, VLANsFile}, slices.Sorted(maps.Keys(s.Files)))
	var all strings.Builder
	for _, k := range slices.Sorted(maps.Keys(s.Files)) {
		all.WriteString("# " + k + "\n")
		all.Write(s.Files[k])
	}
	golden := filepath.Join("testdata", "arvore.golden.yaml")
	if *update {
		require.NoError(t, os.MkdirAll("testdata", 0o750))
		require.NoError(t, os.WriteFile(golden, []byte(all.String()), 0o600))
	}
	want, err := os.ReadFile(golden) // #nosec G304 -- arquivo-ouro do teste
	require.NoError(t, err)
	assert.Equal(t, string(want), all.String())
}

func TestArvoreNaoDependeDaOrdem(t *testing.T) {
	a, err := Build(cenario())
	require.NoError(t, err)
	in := cenario()
	slices.Reverse(in.View.Devices)
	slices.Reverse(in.View.Interfaces)
	slices.Reverse(in.Paths)
	b, err := Build(in)
	require.NoError(t, err)
	assert.Equal(t, a, b)
}

func TestR10_HistoricoSemSegredos(t *testing.T) {
	s, err := Build(cenario())
	require.NoError(t, err)
	for p, raw := range s.Files {
		for _, proibido := range []string{"perfil-secreto", "credential", "community", "password", "senha", "token", "monitorar"} {
			assert.NotContains(t, strings.ToLower(string(raw)), proibido, p)
		}
	}
}

func TestCamposVolateisFicamDeFora(t *testing.T) {
	a, err := Build(cenario())
	require.NoError(t, err)
	in := cenario()
	in.View.Interfaces[0].OperUp = on(false)
	in.View.Interfaces[0].SpeedMbps = 10
	in.View.Interfaces[0].IfIndex = 99
	in.View.Links[0].LastSeen = time.Now().Add(time.Hour)
	b, err := Build(in)
	require.NoError(t, err)
	assert.Equal(t, a, b, "estado operacional, velocidade, ifIndex e horário não entram")
	assert.True(t, Diff(a.Files, b).Empty())
}

func TestNomesInseguroNaoSaemDoDiretorio(t *testing.T) {
	assert.Equal(t, "devices/sem-site/etc_passwd.yaml", DeviceFile("", "../etc/passwd"))
	assert.Equal(t, "devices/pop_x/sem-nome.yaml", DeviceFile("pop/x", ".."))
}

func TestDeviceComFalhaDeLeituraMantemOArquivo(t *testing.T) {
	in := cenario()
	in.View.Failures = []model.Failure{{Device: "sw-centro-01", Error: "timeout"}}
	s, err := Build(in)
	require.NoError(t, err)
	assert.NotContains(t, s.Files, "devices/pop-centro/SW-CENTRO-01.yaml")
	assert.Equal(t, []string{"SW-CENTRO-01.yaml"}, s.Keep)
}

func TestResumoDasMudancas(t *testing.T) {
	a, err := Build(cenario())
	require.NoError(t, err)
	in := cenario()
	in.View.Interfaces[0].TaggedVLANs = []uint16{10, 20, 30}
	in.View.Links = nil
	in.Paths = in.Paths[1:]
	in.Sites["RB-CENTRO-01"] = "pop-norte" // mudou de site: conta uma vez
	b, err := Build(in)
	require.NoError(t, err)
	sum := Diff(a.Files, b)
	assert.Equal(t, Summary{Devices: 2, Links: 1, VLANs: 1}, sum)
	assert.Equal(t, "ciclo 42: 2 devices, 1 enlaces e 1 VLANs alterados", sum.Message(42))
	assert.Equal(t, Summary{Devices: 2, Links: 1, VLANs: 2}, Diff(nil, a), "primeiro ciclo: tudo novo")
}

// Repositório de verdade: exige git no PATH (o runner do CI e a imagem têm).
func saveIn(t *testing.T, dir string, in Input, run int64) Result {
	t.Helper()
	s, err := Build(in)
	require.NoError(t, err)
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	r, err := Save(ctx, Options{Dir: dir, AuthorName: "palantir", AuthorEmail: "palantir@localhost"}, s, run)
	require.NoError(t, err)
	return r
}

func gitOut(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := exec.CommandContext(t.Context(), "git", append([]string{"-C", dir}, args...)...).CombinedOutput() // #nosec G204 -- teste
	require.NoError(t, err, string(out))
	return string(out)
}

func TestR3_CicloSemMudancaNaoGeraCommit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git fora do PATH")
	}
	dir := filepath.Join(t.TempDir(), "historico")
	r := saveIn(t, dir, cenario(), 1)
	assert.True(t, r.Committed)
	r = saveIn(t, dir, cenario(), 2)
	assert.False(t, r.Committed, "mesmo estado: nenhum commit")
	assert.Equal(t, "1\n", gitOut(t, dir, "rev-list", "--count", "HEAD"))
	assert.Contains(t, gitOut(t, dir, "log", "-1", "--format=%an <%ae> %s"), "palantir <palantir@localhost> ciclo 1:")
}

func TestDiffEntreDoisCiclosMostraAMudanca(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git fora do PATH")
	}
	dir := filepath.Join(t.TempDir(), "historico")
	saveIn(t, dir, cenario(), 1)
	in := cenario()
	in.View.Interfaces[0].TaggedVLANs = []uint16{10, 20, 30} // VLAN 30 liberada na porta
	r := saveIn(t, dir, in, 2)
	require.True(t, r.Committed)
	assert.Equal(t, Summary{Devices: 1}, r.Summary)
	diff := gitOut(t, dir, "show", "--format=%s", "--unified=0", "HEAD")
	assert.Contains(t, diff, "ciclo 2: 1 devices, 0 enlaces e 0 VLANs alterados")
	assert.Contains(t, diff, "-    tagged_vlans: [10, 20]\n+    tagged_vlans: [10, 20, 30]")
	assert.Equal(t, 2, strings.Count(diff, "\n-")+strings.Count(diff, "\n+")-2, "só a linha da porta muda (fora os cabeçalhos ---/+++)")
}

func TestDeviceQueSumiuSaiEOComFalhaFica(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git fora do PATH")
	}
	dir := filepath.Join(t.TempDir(), "historico")
	saveIn(t, dir, cenario(), 1)

	in := cenario()
	in.View.Failures = []model.Failure{{Device: "sw-centro-01", Error: "timeout"}}
	in.View.Devices = in.View.Devices[1:]
	in.View.Interfaces = in.View.Interfaces[1:]
	r := saveIn(t, dir, in, 2)
	assert.False(t, r.Committed, "o device com falha fica como estava")
	assert.FileExists(t, filepath.Join(dir, "devices/pop-centro/SW-CENTRO-01.yaml"))

	in.View.Failures = nil
	r = saveIn(t, dir, in, 3)
	assert.True(t, r.Committed)
	assert.NoFileExists(t, filepath.Join(dir, "devices/pop-centro/SW-CENTRO-01.yaml"))
}

func TestFalhaDoGitVoltaComoErro(t *testing.T) {
	s, err := Build(cenario())
	require.NoError(t, err)
	t.Setenv("PATH", t.TempDir()) // sem git no PATH
	_, err = Save(t.Context(), Options{Dir: filepath.Join(t.TempDir(), "h")}, s, 1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "git init")
}

func TestR10_DiretorioComOutrosArquivosERecusado(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git fora do PATH")
	}
	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "secrets.yaml"), []byte("netbox_token: x"), 0o600))
	s, err := Build(cenario())
	require.NoError(t, err)
	_, err = Save(t.Context(), Options{Dir: dir, AuthorName: "palantir", AuthorEmail: "palantir@localhost"}, s, 1)
	require.Error(t, err)
	assert.Contains(t, err.Error(), "não está vazio")
	assert.NoDirExists(t, filepath.Join(dir, ".git"))
}

func TestR10_ArquivoEstranhoNoRepositorioNaoEntraNoGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git fora do PATH")
	}
	dir := filepath.Join(t.TempDir(), "historico")
	saveIn(t, dir, cenario(), 1)
	require.NoError(t, os.WriteFile(filepath.Join(dir, "segredo.txt"), []byte("x"), 0o600))
	in := cenario()
	in.View.Interfaces[0].Description = "uplink novo"
	require.True(t, saveIn(t, dir, in, 2).Committed)
	assert.NotContains(t, gitOut(t, dir, "ls-files"), "segredo.txt")
}

func TestIndexLockAbandonadoNaoTravaOHistorico(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git fora do PATH")
	}
	dir := filepath.Join(t.TempDir(), "historico")
	saveIn(t, dir, cenario(), 1)
	lock := filepath.Join(dir, ".git", "index.lock")
	require.NoError(t, os.WriteFile(lock, nil, 0o600))
	old := time.Now().Add(-time.Hour)
	require.NoError(t, os.Chtimes(lock, old, old))
	in := cenario()
	in.View.Interfaces[0].Description = "uplink novo"
	assert.True(t, saveIn(t, dir, in, 2).Committed)
}

func TestMudancaSemCommitNoCicloAnteriorEntraNoResumo(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git fora do PATH")
	}
	dir := filepath.Join(t.TempDir(), "historico")
	saveIn(t, dir, cenario(), 1)
	in := cenario()
	in.View.Interfaces[0].Description = "uplink novo"
	// Ciclo que gravou os arquivos e morreu antes do commit.
	s, err := Build(in)
	require.NoError(t, err)
	root, err := os.OpenRoot(dir)
	require.NoError(t, err)
	old, err := readTree(t.Context(), root)
	require.NoError(t, err)
	require.NoError(t, writeTree(t.Context(), root, old, s))
	require.NoError(t, root.Close())

	r := saveIn(t, dir, in, 3)
	require.True(t, r.Committed)
	assert.Equal(t, Summary{Devices: 1}, r.Summary, "o resumo compara com o último commit")
}

func TestNomesQueColidemNaoSeSobrescrevem(t *testing.T) {
	in := cenario()
	in.View.Devices = append(in.View.Devices, model.Device{Name: "sw/01"}, model.Device{Name: "sw_01"})
	s, err := Build(in)
	require.NoError(t, err)
	assert.Contains(t, s.Files, "devices/sem-site/sw_01.yaml")
	assert.Contains(t, s.Files, "devices/sem-site/sw_01_2.yaml")
}

func TestOrigemDoEnlaceNaoDependeDaOrdem(t *testing.T) {
	in := cenario()
	l := in.View.Links[0]
	rev := model.Link{A: l.B, B: l.A, Source: model.LinkSource("cdp")}
	in.View.Links = []model.Link{l, rev}
	a, err := Build(in)
	require.NoError(t, err)
	in.View.Links = []model.Link{rev, l}
	b, err := Build(in)
	require.NoError(t, err)
	assert.Equal(t, a.Files[LinksFile], b.Files[LinksFile])
	assert.Contains(t, string(a.Files[LinksFile]), "source: cdp")
}
