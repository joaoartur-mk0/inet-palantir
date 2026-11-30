package config

import (
	"fmt"
	"net/netip"
	"regexp"
	"slices"
	"strings"
)

// Import configura a importação automática (ADR 0006). Site e role não
// vêm de nenhuma fonte: saem destas regras, na ordem em que aparecem; a
// primeira que casar vale. Device sem regra de site ou de role não é
// criado: vai para a planilha de divergências.
type Import struct {
	// OutputDir recebe as planilhas CSV de cada execução.
	OutputDir string     `yaml:"output_dir"`
	Sites     []SiteRule `yaml:"sites"`
	Roles     []RoleRule `yaml:"roles"`
	// RetentionRuns é quantas execuções ficam no banco (ADR 0007); as mais
	// antigas são apagadas ao fim de cada importação.
	RetentionRuns int `yaml:"retention_runs"`
}

// SiteRule leva ao site (slug no NetBox) os devices cujo nome casa com a
// expressão Name ou cujo IP de gerência está numa das Subnets. Pelo menos
// uma das duas é obrigatória.
type SiteRule struct {
	Site    string   `yaml:"site"`
	Name    string   `yaml:"name"`
	Subnets []string `yaml:"subnets"`

	re       *regexp.Regexp
	prefixes []netip.Prefix
}

// RoleRule leva à role (slug no NetBox) os devices que casam com todos os
// critérios preenchidos: platform numa lista, modelo ou nome por expressão.
// Pelo menos um é obrigatório.
type RoleRule struct {
	Role      string   `yaml:"role"`
	Platforms []string `yaml:"platforms"`
	Model     string   `yaml:"model"`
	Name      string   `yaml:"name"`

	modelRe, nameRe *regexp.Regexp
}

// Expressões das regras não diferenciam caixa e casam com o nome do device
// em maiúsculas e sem domínio (normalize.DeviceKey).
func compileRule(expr string) (*regexp.Regexp, error) {
	if expr == "" {
		return nil, nil
	}
	return regexp.Compile("(?i)" + expr)
}

// reSlug é o formato de slug que o NetBox aceita: o site e a role das
// regras são slugs, e a importação os procura exatamente como escritos.
var reSlug = regexp.MustCompile(`^[-a-zA-Z0-9_]+$`)

// ValidSlug informa se s é um slug que o NetBox aceita.
func ValidSlug(s string) bool { return reSlug.MatchString(s) }

// ParseSubnet aceita uma sub-rede em CIDR ou um IP sozinho, que vale como
// /32 (IPv4) ou /128 (IPv6). IPv4 mapeado em IPv6 vira IPv4. Usado em
// import.sites[].subnets, netbox.webhook_sources e trusted_proxies.
func ParseSubnet(s string) (netip.Prefix, bool) {
	s = strings.TrimSpace(s)
	if p, err := netip.ParsePrefix(s); err == nil {
		if a := p.Addr(); a.Is4In6() {
			if p.Bits() < 96 {
				return netip.Prefix{}, false
			}
			p = netip.PrefixFrom(a.Unmap(), p.Bits()-96)
		}
		return p.Masked(), true
	}
	a, err := netip.ParseAddr(s)
	if err != nil || a.Zone() != "" {
		return netip.Prefix{}, false
	}
	a = a.Unmap()
	return netip.PrefixFrom(a, a.BitLen()), true
}

// compile prepara as regras; devolve um erro por regra inválida.
func (i *Import) compile() []error {
	var errs []error
	for k := range i.Sites {
		r := &i.Sites[k]
		where := fmt.Sprintf("import.sites[%d]", k)
		if strings.TrimSpace(r.Site) == "" {
			errs = append(errs, fmt.Errorf("%s.site: obrigatório", where))
		} else if !reSlug.MatchString(r.Site) {
			errs = append(errs, fmt.Errorf("%s.site: %q não é um slug do NetBox (use letras, números, - e _)", where, r.Site))
		}
		if r.Name == "" && len(r.Subnets) == 0 {
			errs = append(errs, fmt.Errorf("%s: informe name ou subnets", where))
		}
		re, err := compileRule(r.Name)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s.name: expressão inválida: %w", where, err))
		}
		r.re = re
		r.prefixes = r.prefixes[:0]
		for _, s := range r.Subnets {
			p, ok := ParseSubnet(s)
			if !ok {
				errs = append(errs, fmt.Errorf("%s.subnets: %q inválida: use uma sub-rede em CIDR (10.0.0.0/24) ou um IP (10.0.0.1)", where, s))
				continue
			}
			r.prefixes = append(r.prefixes, p)
		}
	}
	for k := range i.Roles {
		r := &i.Roles[k]
		where := fmt.Sprintf("import.roles[%d]", k)
		if strings.TrimSpace(r.Role) == "" {
			errs = append(errs, fmt.Errorf("%s.role: obrigatório", where))
		} else if !reSlug.MatchString(r.Role) {
			errs = append(errs, fmt.Errorf("%s.role: %q não é um slug do NetBox (use letras, números, - e _)", where, r.Role))
		}
		if r.Model == "" && r.Name == "" && len(r.Platforms) == 0 {
			errs = append(errs, fmt.Errorf("%s: informe platforms, model ou name", where))
		}
		var err error
		if r.modelRe, err = compileRule(r.Model); err != nil {
			errs = append(errs, fmt.Errorf("%s.model: expressão inválida: %w", where, err))
		}
		if r.nameRe, err = compileRule(r.Name); err != nil {
			errs = append(errs, fmt.Errorf("%s.name: expressão inválida: %w", where, err))
		}
	}
	return errs
}

// Prepare compila as regras fora do Validate (testes e o instalador).
func (i *Import) Prepare() error {
	if errs := i.compile(); len(errs) > 0 {
		return fmt.Errorf("%w", errs[0])
	}
	return nil
}

// SiteFor devolve o site do device e a regra que o escolheu. As regras
// precisam ter passado por Validate ou Prepare.
func (i *Import) SiteFor(nameKey string, ip netip.Addr) (site, rule string, ok bool) {
	ip = ip.Unmap() // IPv4 mapeado em IPv6 casa com a sub-rede IPv4
	for k, r := range i.Sites {
		if r.re != nil && r.re.MatchString(nameKey) {
			return r.Site, fmt.Sprintf("import.sites[%d] (nome)", k), true
		}
		if ip.IsValid() && slices.ContainsFunc(r.prefixes, func(p netip.Prefix) bool { return p.Contains(ip) }) {
			return r.Site, fmt.Sprintf("import.sites[%d] (sub-rede)", k), true
		}
	}
	return "", "", false
}

// RoleFor devolve a role do device e a regra que a escolheu.
func (i *Import) RoleFor(nameKey, platform, model string) (role, rule string, ok bool) {
	for k, r := range i.Roles {
		if len(r.Platforms) > 0 && !slices.Contains(r.Platforms, platform) {
			continue
		}
		if r.modelRe != nil && !r.modelRe.MatchString(model) {
			continue
		}
		if r.nameRe != nil && !r.nameRe.MatchString(nameKey) {
			continue
		}
		if r.modelRe == nil && r.nameRe == nil && len(r.Platforms) == 0 {
			continue // regra sem critério compilado (não validada)
		}
		return r.Role, fmt.Sprintf("import.roles[%d]", k), true
	}
	return "", "", false
}
