// Command anonymize turns the raw API responses collected from the Netdisco
// and the LibreNMS (deploy/docker/.local/*-raw, outside Git) into the
// anonymized fixtures of testdata/netdisco and testdata/librenms.
//
// IPs, MACs, device names, serials, free texts and SNMP credentials are
// replaced by fictitious values, consistent across every file (the same
// device keeps the same fictitious IP and name in both sources). Nothing is
// written if a real value survives; the values themselves are never printed,
// only written to -leaks (outside Git) when asked.
//
// It is a development tool, not part of the palantir binary:
//
//	go run ./tools/anonymize -raw deploy/docker/.local -out testdata
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
)

// Rules for each kind of response (docs/apis/*/respostas.md).
var (
	netdiscoDevice = Rules{
		"name": Hostname, "dns": Hostname, "ip": Auto, "location": Text, "contact": Text,
		"serial": Serial, "module_serials": Serial, "chassis_id": Auto, "mac": MAC,
		"snmp_engineid": Secret, "vtp_domain": Text,
	}
	netdiscoPorts = Rules{
		"name": Text, "ip": Auto, "mac": MAC, "remote_dns": Hostname, "remote_id": Auto,
		"remote_ip": Auto, "remote_serial": Serial, "pae_last_eapol_frame_source": MAC,
		"pae_authsess_user": Text, "remote_type": Text, // descrição LLDP do vizinho

	}
	netdiscoVLANs   = Rules{"description": VLANName, "ip": Auto}
	netdiscoIPs     = Rules{"alias": Auto, "dns": Hostname, "ip": Auto}
	netdiscoModules = Rules{"serial": Serial, "ip": Auto}
	netdiscoPlain   = Rules{"ip": Auto}

	librenmsDevice = Rules{
		"hostname": Auto, "sysName": Hostname, "display": Hostname, "ip": Auto,
		"dependency_parent_hostname": Hostname, "location": Text, "sysContact": Text,
		"notes": Text, "purpose": Text, "status_reason": Text, "serial": Serial,
		"community": Secret, "authname": Secret, "authpass": Secret, "cryptopass": Secret,
		"snmpEngineID": Secret, "lat": Coordinate, "lng": Coordinate,
	}
	librenmsPorts = Rules{
		"ifAlias": Text, "ifPhysAddress": MAC, "portName": Text, "port_descr_descr": Text,
		"port_descr_circuit": Text, "port_descr_notes": Text, "port_descr_speed": Text,
		"port_descr_type": Text,
	}
	librenmsLinks     = Rules{"remote_hostname": Hostname, "remote_version": Text} // descrição LLDP do vizinho
	librenmsVLANs     = Rules{"vlan_name": VLANName}
	librenmsInventory = Rules{"entPhysicalSerialNum": Serial, "entPhysicalAssetID": Serial, "entPhysicalAlias": Text, "entPhysicalMfgDate": Text}
	librenmsXcvr      = Rules{"serial": Serial}
	librenmsPlain     = Rules{}
)

type fixture struct {
	src   string // regexp of the raw file name, relative to -raw
	dst   string // path relative to -out
	rules Rules
}

// Devices of the sample. The raw files name them dev1..dev3 in the order
// they were collected (docs/apis/*/respostas.md).
var (
	netdiscoSample = map[string]string{"dev1": "rb-mikrotik", "dev2": "sw-huawei", "dev3": "olt-zte"}
	librenmsSample = map[string]string{"dev1": "olt-zte", "dev2": "sw-datacom", "dev3": "sw-huawei"}
)

func manifest() []fixture {
	fx := []fixture{
		{`netdisco-raw/api_v1_search_device_limit_offset_fields__lista\.json`, "netdisco/devices.json", netdiscoDevice},
		{`netdisco-raw/api_v1_statistics__geral\.json`, "netdisco/statistics.json", netdiscoPlain},
		{`librenms-raw/list_devices__lista\.json`, "librenms/devices.json", librenmsDevice},
		{`librenms-raw/list_links__geral\.json`, "librenms/links.json", librenmsLinks},
		{`librenms-raw/ping__geral\.json`, "librenms/ping.json", librenmsPlain},
	}
	const ip = `\d+_\d+_\d+_\d+`
	for _, dev := range sortedKeys(netdiscoSample) {
		label := netdiscoSample[dev]
		for _, f := range []struct {
			suffix, name string
			rules        Rules
		}{
			{"", "device", netdiscoDevice},
			{"_ports", "ports", netdiscoPorts},
			{"_port_vlans", "port_vlans", netdiscoPlain},
			{"_vlans", "vlans", netdiscoVLANs},
			{"_device_ips", "device_ips", netdiscoIPs},
			{"_modules", "modules", netdiscoModules},
		} {
			fx = append(fx, fixture{
				`netdisco-raw/api_v1_object_device_` + ip + f.suffix + `__` + dev + `\.json`,
				"netdisco/" + label + "/" + f.name + ".json", f.rules,
			})
		}
	}
	for _, dev := range sortedKeys(librenmsSample) {
		label := librenmsSample[dev]
		for _, f := range []struct {
			raw, name string
			rules     Rules
		}{
			{"get_device__" + dev, "device", librenmsDevice},
			{"get_device_ports__" + dev + "-completo", "ports", librenmsPorts},
			{"get_vlans__" + dev, "vlans", librenmsVLANs},
			{"get_links__" + dev, "links", librenmsLinks},
			{"get_inventory_for_device__" + dev, "inventory", librenmsInventory},
			{"get_device_ip_addresses__" + dev, "ip", librenmsPlain},
			{"get_port_stack__" + dev, "port_stack", librenmsPlain},
			{"get_device_transceivers__" + dev, "transceivers", librenmsXcvr},
		} {
			fx = append(fx, fixture{
				`librenms-raw/` + regexp.QuoteMeta(f.raw) + `\.json`,
				"librenms/" + label + "/" + f.name + ".json", f.rules,
			})
		}
	}
	return fx
}

func sortedKeys(m map[string]string) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func main() {
	raw := flag.String("raw", "deploy/docker/.local", "diretório com netdisco-raw/ e librenms-raw/ (fora do Git)")
	out := flag.String("out", "testdata", "diretório de saída dos fixtures")
	leaks := flag.String("leaks", "", "arquivo (fora do Git) onde listar os valores vazados, para depuração")
	deny := flag.String("deny", "", "arquivo (fora do Git) com termos, um por linha, que nunca podem aparecer (ex.: nome da empresa)")
	flag.Parse()
	terms, err := readDeny(*deny)
	if err != nil {
		fmt.Fprintln(os.Stderr, "anonymize:", err)
		os.Exit(1)
	}
	if err := run(*raw, *out, *leaks, terms); err != nil {
		fmt.Fprintln(os.Stderr, "anonymize:", err)
		os.Exit(1)
	}
}

func readDeny(path string) ([]string, error) {
	if path == "" {
		return nil, nil
	}
	b, err := os.ReadFile(path) // #nosec G304 -- caminho informado pelo desenvolvedor
	if err != nil {
		return nil, err
	}
	var terms []string
	for _, l := range strings.Split(string(b), "\n") {
		if l = strings.TrimSpace(l); l != "" && !strings.HasPrefix(l, "#") {
			terms = append(terms, strings.ToLower(l))
		}
	}
	return terms, nil
}

func run(rawDir, outDir, leaksFile string, deny []string) error {
	a := New()
	type result struct {
		dst  string
		data any
	}
	fixtures := manifest()
	inputs := make([]any, len(fixtures))
	for i, f := range fixtures {
		src, err := find(rawDir, f.src)
		if err != nil {
			return err
		}
		if inputs[i], err = decode(src); err != nil {
			return err
		}
		a.Learn(inputs[i])
	}
	results := make([]result, len(fixtures))
	for i, f := range fixtures {
		results[i] = result{f.dst, a.Walk(inputs[i], f.rules)}
	}

	encoded := make(map[string][]byte, len(results))
	var strict, soft []string
	for _, r := range results {
		b, err := encode(a.Scrub(r.data))
		if err != nil {
			return fmt.Errorf("%s: %w", r.dst, err)
		}
		encoded[r.dst] = b
		l := a.Leaks(string(b))
		for _, term := range deny {
			if strings.Contains(strings.ToLower(string(b)), term) {
				l = append(l, term)
			}
		}
		if len(l) > 0 {
			fmt.Printf("VAZAMENTO %s: %d valor(es) real(is)\n", r.dst, len(l))
			for _, v := range l {
				strict = append(strict, r.dst+"\t"+v)
			}
		}
		if l := a.TextLeaks(string(b)); len(l) > 0 {
			fmt.Printf("aviso     %s: %d texto(s) real(is) repetido(s) em campo mantido; revise\n", r.dst, len(l))
			for _, v := range l {
				soft = append(soft, r.dst+"\ttexto\t"+v)
			}
		}
	}
	if leaksFile != "" && len(strict)+len(soft) > 0 {
		if err := os.WriteFile(leaksFile, []byte(strings.Join(append(strict, soft...), "\n")+"\n"), 0o600); err != nil {
			return err
		}
	}
	if len(strict) > 0 {
		return errors.New("valores reais sobreviveram à anonimização; nada foi gravado")
	}

	for _, r := range results {
		dst := filepath.Join(outDir, r.dst)
		// Diretório de fixtures versionados: precisa do bit x.
		// nosemgrep: incorrect-default-permission
		if err := os.MkdirAll(filepath.Dir(dst), 0o750); err != nil {
			return err
		}
		if err := os.WriteFile(dst, encoded[r.dst], 0o644); err != nil { // #nosec G306 -- fixtures anonimizados e versionados no Git: 0644 como todo arquivo do repositório
			return err
		}
	}
	fmt.Printf("%d fixtures gravados em %s\n", len(results), outDir)
	return nil
}

// find returns the single raw file whose path relative to dir matches pattern.
func find(dir, pattern string) (string, error) {
	re := regexp.MustCompile("^" + pattern + "$")
	sub, _ := filepath.Split(pattern)
	entries, err := os.ReadDir(filepath.Join(dir, filepath.Clean(strings.ReplaceAll(sub, `\`, ""))))
	if err != nil {
		return "", err
	}
	var found []string
	for _, e := range entries {
		rel := filepath.ToSlash(filepath.Join(filepath.Clean(strings.ReplaceAll(sub, `\`, "")), e.Name()))
		if re.MatchString(rel) {
			found = append(found, filepath.Join(dir, rel))
		}
	}
	if len(found) != 1 {
		return "", fmt.Errorf("padrão %s: %d arquivos encontrados (esperado 1)", pattern, len(found))
	}
	return found[0], nil
}

func decode(path string) (any, error) {
	b, err := os.ReadFile(path) // #nosec G304 -- caminho vem do manifesto fixo
	if err != nil {
		return nil, err
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	var v any
	if err := d.Decode(&v); err != nil {
		return nil, fmt.Errorf("%s: %w", filepath.Base(path), err)
	}
	return v, nil
}

func encode(v any) ([]byte, error) {
	var buf bytes.Buffer
	e := json.NewEncoder(&buf)
	e.SetEscapeHTML(false)
	e.SetIndent("", "  ")
	if err := e.Encode(v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
