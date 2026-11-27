// Package httpapi é o cliente HTTP comum às fontes (NetBox, Netdisco e
// LibreNMS): autenticação por cabeçalho, limite de requisições simultâneas
// e timeout por requisição (R12), corpo limitado e erros sem segredo (R10).
package httpapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
)

// MaxBody é o maior corpo de resposta aceito. Listas grandes do LibreNMS
// (portas de um chassi cheio) ficam bem abaixo disso.
const MaxBody = 64 << 20

// Client faz requisições a uma ferramenta.
type Client struct {
	name string
	base *url.URL
	hc   *http.Client
	auth func(*http.Request)
	sem  chan struct{}
	max  int64 // maior corpo aceito
}

// New cria o cliente da ferramenta name em baseURL. auth acrescenta a
// autenticação à requisição (cabeçalho; o contexto da requisição está
// disponível); o valor nunca aparece em erro nem em log.
func New(name, baseURL string, api config.API, auth func(*http.Request)) (*Client, error) {
	u, err := url.Parse(strings.TrimRight(baseURL, "/"))
	if err != nil || u.Host == "" || (u.Scheme != "http" && u.Scheme != "https") {
		return nil, fmt.Errorf("%s: URL base inválida", name)
	}
	if api.Concurrency < 1 || api.Timeout <= 0 {
		return nil, fmt.Errorf("%s: concorrência e timeout são obrigatórios (R12)", name)
	}
	tr := http.DefaultTransport.(*http.Transport).Clone()
	tr.MaxConnsPerHost = api.Concurrency
	tr.MaxIdleConnsPerHost = api.Concurrency
	return &Client{
		name: name,
		base: u,
		hc:   &http.Client{Timeout: api.Timeout, Transport: tr},
		auth: auth,
		sem:  make(chan struct{}, api.Concurrency),
		max:  MaxBody,
	}, nil
}

// BaseURL é a URL base da ferramenta, sem barra no fim.
func (c *Client) BaseURL() string { return c.base.String() }

// Name é o nome da ferramenta, usado nas mensagens de erro.
func (c *Client) Name() string { return c.name }

// StatusError é uma resposta fora de 2xx.
type StatusError struct {
	Tool    string
	Method  string // GET quando vazio
	Path    string
	Status  int
	Message string // campo message ou error do corpo, curto
}

func (e *StatusError) Error() string {
	method := e.Method
	if method == "" {
		method = http.MethodGet
	}
	msg := fmt.Sprintf("%s: %s %s: HTTP %d", e.Tool, method, e.Path, e.Status)
	if e.Message != "" {
		msg += ": " + e.Message
	}
	return msg
}

// IsNotFound informa se err é um 404. No Netdisco e no LibreNMS, 404 em
// rotas de lista quer dizer "sem dado" (docs/apis).
func IsNotFound(err error) bool {
	var se *StatusError
	return errors.As(err, &se) && se.Status == http.StatusNotFound
}

// Path monta um caminho com cada segmento escapado (nomes de porta têm "/").
func Path(segments ...string) string {
	var b strings.Builder
	for _, s := range segments {
		b.WriteByte('/')
		b.WriteString(url.PathEscape(strings.Trim(s, "/")))
	}
	return b.String()
}

// Get faz GET em path (já escapado, relativo à URL base) e decodifica a
// resposta JSON em out.
func (c *Client) Get(ctx context.Context, path string, query url.Values, out any) error {
	return c.request(ctx, http.MethodGet, path, query, nil, out)
}

// Send faz uma requisição de gravação (POST, PATCH, DELETE) com in em JSON
// (nil = sem corpo) e decodifica a resposta em out. Quem chama confere o
// Mode antes (R2). O corpo enviado nunca aparece no erro (R10).
func (c *Client) Send(ctx context.Context, method, path string, in, out any) error {
	var body []byte
	if in != nil {
		var err error
		if body, err = json.Marshal(in); err != nil {
			return fmt.Errorf("%s: %s %s: corpo: %w", c.name, method, path, err)
		}
	}
	return c.request(ctx, method, path, nil, body, out)
}

func (c *Client) request(ctx context.Context, method, path string, query url.Values, body []byte, out any) error {
	select {
	case c.sem <- struct{}{}:
		defer func() { <-c.sem }()
	case <-ctx.Done():
		return fmt.Errorf("%s: %s %s: %w", c.name, method, path, ctx.Err())
	}

	u := c.base.String() + path
	if len(query) > 0 {
		u += "?" + query.Encode()
	}
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, u, rd)
	if err != nil {
		return fmt.Errorf("%s: %s %s: %w", c.name, method, path, err)
	}
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.auth != nil {
		c.auth(req)
	}

	resp, err := c.hc.Do(req)
	if err != nil {
		return fmt.Errorf("%s: %s %s: %w", c.name, method, path, unwrapURL(err))
	}
	defer func() { _ = resp.Body.Close() }()

	raw, err := io.ReadAll(io.LimitReader(resp.Body, c.max+1))
	if err != nil {
		return fmt.Errorf("%s: %s %s: ler resposta: %w", c.name, method, path, unwrapURL(err))
	}
	if int64(len(raw)) > c.max {
		return fmt.Errorf("%s: %s %s: resposta maior que o limite de %d bytes", c.name, method, path, c.max)
	}
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		se := &StatusError{Tool: c.name, Path: path, Status: resp.StatusCode, Message: shortMessage(raw)}
		if method != http.MethodGet {
			se.Method = method
		}
		return se
	}
	if out == nil {
		return nil
	}
	if err := json.Unmarshal(raw, out); err != nil {
		return fmt.Errorf("%s: %s %s: resposta fora do contrato: %w", c.name, method, path, err)
	}
	return nil
}

// Do envia uma requisição já montada (usado pelo cliente gerado do NetBox),
// com autenticação e o mesmo limite de requisições simultâneas. A vaga só
// é liberada quando o corpo da resposta é fechado, para o limite cobrir
// também a leitura (R12). O corpo fica limitado ao tamanho máximo.
func (c *Client) Do(req *http.Request) (*http.Response, error) {
	ctx := req.Context()
	select {
	case c.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, fmt.Errorf("%s: %s %s: %w", c.name, req.Method, req.URL.Path, ctx.Err())
	}
	release := sync.OnceFunc(func() { <-c.sem })
	if !c.inBase(req.URL) {
		release()
		return nil, fmt.Errorf("%s: %s fora da URL base", c.name, req.URL.Path)
	}
	req.Header.Set("Accept", "application/json")
	if c.auth != nil {
		c.auth(req)
	}
	resp, err := c.hc.Do(req) // #nosec G704 -- inBase conferiu esquema, host e caminho contra a URL configurada; fora dela nada é enviado (R10)
	if err != nil {
		release()
		return nil, fmt.Errorf("%s: %s %s: %w", c.name, req.Method, req.URL.Path, unwrapURL(err))
	}
	resp.Body = &releaseOnClose{ReadCloser: http.MaxBytesReader(nil, resp.Body, c.max), release: release}
	return resp, nil
}

// inBase informa se u está sob a URL base: mesmo esquema e host:porta, e
// caminho igual à base ou abaixo dela. Só então o token é enviado (R10).
func (c *Client) inBase(u *url.URL) bool {
	if u.Scheme != c.base.Scheme || u.Host != c.base.Host {
		return false
	}
	base := strings.TrimRight(c.base.Path, "/")
	return base == "" || u.Path == base || strings.HasPrefix(u.Path, base+"/")
}

// releaseOnClose libera a vaga de concorrência quando o corpo é fechado.
type releaseOnClose struct {
	io.ReadCloser
	release func()
}

func (r *releaseOnClose) Close() error {
	defer r.release()
	return r.ReadCloser.Close()
}

// unwrapURL tira a URL completa do erro do net/http: o caminho já está na
// mensagem e a query não precisa aparecer.
func unwrapURL(err error) error {
	var ue *url.Error
	if errors.As(err, &ue) {
		if ue.Timeout() {
			return fmt.Errorf("timeout: %w", ue.Err)
		}
		return ue.Err
	}
	return err
}

// shortMessage extrai message ou error do corpo de erro, até 200 bytes.
func shortMessage(body []byte) string {
	var m struct {
		Message string `json:"message"`
		Error   string `json:"error"`
	}
	if json.Unmarshal(body, &m) != nil {
		return ""
	}
	s := m.Message
	if s == "" {
		s = m.Error
	}
	return Truncate(s, 200)
}

// Truncate corta s em até n bytes sem partir um caractere UTF-8.
func Truncate(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}
