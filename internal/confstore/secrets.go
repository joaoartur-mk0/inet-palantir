package confstore

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"slices"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.yaml.in/yaml/v3"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/secretbox"
	"github.com/joaoartur-mk0/inet-palantir/internal/store"
)

// Ações gravadas em secrets_history.
const (
	SecretSet    = "set"
	SecretRemove = "remove"
	SecretRotate = "rotate"
)

// ErrNoSecrets é o banco sem nenhum segredo.
var ErrNoSecrets = errors.New("o banco não tem nenhum segredo")

// Secrets guarda os segredos no banco, cifrados com a chave mestra (R10).
// Cada chave de primeiro nível do antigo secrets.yaml é uma linha; o
// documento inteiro é remontado só em memória, para o mesmo carregador do
// arquivo (config.SetSecretsYAML) validar e ler.
type Secrets struct {
	Pool *pgxpool.Pool
	Key  *secretbox.Key
}

// Document devolve o documento YAML com todos os segredos, decifrados.
// Sem nenhum segredo no banco, devolve ErrNoSecrets.
func (s Secrets) Document(ctx context.Context) ([]byte, error) {
	cur, err := s.read(ctx, store.New(s.Pool))
	if err != nil {
		return nil, err
	}
	if len(cur) == 0 {
		return nil, ErrNoSecrets
	}
	return joinDoc(cur)
}

// read decifra todas as linhas. Uma linha cifrada com outra chave é erro,
// com o key_id (nunca o valor).
func (s Secrets) read(ctx context.Context, q *store.Queries) (map[string][]byte, error) {
	rows, err := q.ListSecrets(ctx)
	if err != nil {
		return nil, fmt.Errorf("ler segredos do banco: %w", err)
	}
	out := make(map[string][]byte, len(rows))
	for _, r := range rows {
		if r.KeyID != s.Key.ID() {
			return nil, fmt.Errorf("segredo %s cifrado com a chave %s, mas a chave mestra carregada é %s (arquivo errado ou rotação incompleta)", r.Name, r.KeyID, s.Key.ID())
		}
		pt, err := s.Key.Open(r.Name, r.Nonce, r.Ciphertext)
		if err != nil {
			return nil, fmt.Errorf("segredo %s: %w", r.Name, err)
		}
		out[r.Name] = pt
	}
	return out, nil
}

// Save troca os segredos do banco pelo documento doc (um secrets.yaml
// inteiro), gravado por user. Só as chaves que mudaram são cifradas de
// novo; as que saíram do documento são apagadas. Cada mudança fica no
// histórico, sem o valor. Devolve as chaves alteradas. Não valida o
// conteúdo: o chamador valida antes com o carregador da configuração.
func (s Secrets) Save(ctx context.Context, doc []byte, user string) ([]string, error) {
	next, err := splitDoc(doc)
	if err != nil {
		return nil, err
	}
	var changed []string
	err = pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		changed = nil
		q := store.New(tx)
		if err := q.LockSecrets(ctx); err != nil {
			return fmt.Errorf("travar segredos: %w", err)
		}
		cur, err := s.read(ctx, q)
		if err != nil {
			return err
		}
		for _, name := range sortedKeys(next) {
			if old, ok := cur[name]; ok && bytes.Equal(old, next[name]) {
				continue
			}
			if err := s.put(ctx, q, name, next[name], user, SecretSet); err != nil {
				return err
			}
			changed = append(changed, name)
		}
		for _, name := range sortedKeys(cur) {
			if _, ok := next[name]; ok {
				continue
			}
			if err := q.DeleteSecret(ctx, name); err != nil {
				return fmt.Errorf("apagar segredo %s: %w", name, err)
			}
			if err := q.InsertSecretHistory(ctx, store.InsertSecretHistoryParams{Name: name, Action: SecretRemove, KeyID: s.Key.ID(), UserName: user}); err != nil {
				return fmt.Errorf("histórico do segredo %s: %w", name, err)
			}
			changed = append(changed, name)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return changed, nil
}

// put cifra e grava uma linha, com o histórico.
func (s Secrets) put(ctx context.Context, q *store.Queries, name string, value []byte, user, action string) error {
	nonce, ct, err := s.Key.Seal(name, value)
	if err != nil {
		return err
	}
	if err := q.UpsertSecret(ctx, store.UpsertSecretParams{Name: name, KeyID: s.Key.ID(), Nonce: nonce, Ciphertext: ct, UserName: user}); err != nil {
		return fmt.Errorf("gravar segredo %s: %w", name, err)
	}
	if err := q.InsertSecretHistory(ctx, store.InsertSecretHistoryParams{Name: name, Action: action, KeyID: s.Key.ID(), UserName: user}); err != nil {
		return fmt.Errorf("histórico do segredo %s: %w", name, err)
	}
	return nil
}

// Rotate decifra todos os segredos e as credenciais dos devices com a
// chave atual e os cifra com next, numa transação: ou todos passam para a
// chave nova, ou nenhum. Devolve quantos foram recifrados.
func (s Secrets) Rotate(ctx context.Context, next *secretbox.Key, user string) (int, error) {
	var n int
	err := pgx.BeginFunc(ctx, s.Pool, func(tx pgx.Tx) error {
		q := store.New(tx)
		if err := q.LockSecrets(ctx); err != nil {
			return fmt.Errorf("travar segredos: %w", err)
		}
		cur, err := s.read(ctx, q)
		if err != nil {
			return err
		}
		to := Secrets{Pool: s.Pool, Key: next}
		for _, name := range sortedKeys(cur) {
			if err := to.put(ctx, q, name, cur[name], user, SecretRotate); err != nil {
				return err
			}
		}
		if err := q.LockDeviceCredentials(ctx); err != nil {
			return fmt.Errorf("travar credenciais: %w", err)
		}
		creds, err := rotateDeviceCredentials(ctx, q, s.Key, next, user)
		if err != nil {
			return err
		}
		n = len(cur) + creds
		return nil
	})
	return n, err
}

// History devolve as últimas trocas de segredos (sem valores).
func (s Secrets) History(ctx context.Context, limit int32) ([]store.SecretsHistory, error) {
	rows, err := store.New(s.Pool).ListSecretHistory(ctx, limit)
	if err != nil {
		return nil, fmt.Errorf("histórico dos segredos: %w", err)
	}
	return rows, nil
}

// LoadSecrets põe em cfg os segredos do banco. Na primeira carga, com o
// banco sem nenhum segredo, importa o secrets.yaml (se existir) já
// cifrado: nada muda de comportamento. Depois disso o arquivo não é mais
// lido, e o log avisa para removê-lo.
func LoadSecrets(ctx context.Context, sec Secrets, cfg *config.Config, secretsPath string, log *slog.Logger) error {
	doc, err := sec.Document(ctx)
	switch {
	case errors.Is(err, ErrNoSecrets):
		raw, ferr := config.ReadSecretsFile(secretsPath)
		if ferr != nil {
			return fmt.Errorf("%w e não foi possível importar o arquivo: %w", ErrNoSecrets, ferr)
		}
		if err := cfg.SetSecretsYAML(raw, secretsPath); err != nil {
			return err
		}
		if _, err := sec.Save(ctx, raw, SeedUser); err != nil {
			return err
		}
		log.WarnContext(ctx, "segredos importados do secrets.yaml para o banco, cifrados: guarde uma cópia da chave mestra e apague o arquivo", "arquivo", secretsPath, "chave", sec.Key.ID())
		return nil
	case err != nil:
		return err
	}
	if err := cfg.SetSecretsYAML(doc, "do banco"); err != nil {
		return err
	}
	if _, err := os.Stat(secretsPath); err == nil {
		log.WarnContext(ctx, "secrets.yaml não é mais lido (config_storage: database): apague o arquivo depois de conferir o banco", "arquivo", secretsPath)
	}
	return nil
}

// splitDoc separa o documento em chaves de primeiro nível, cada uma com o
// seu valor em YAML.
func splitDoc(doc []byte) (map[string][]byte, error) {
	var root yaml.Node
	if err := yaml.Unmarshal(doc, &root); err != nil {
		// Sem a mensagem do parser: ela pode citar um trecho (R10).
		return nil, errors.New("segredos: YAML inválido")
	}
	out := map[string][]byte{}
	if root.Kind == 0 {
		return out, nil
	}
	if len(root.Content) != 1 || root.Content[0].Kind != yaml.MappingNode {
		return nil, errors.New("segredos: o primeiro nível precisa ser um mapa de chaves")
	}
	m := root.Content[0]
	for i := 0; i+1 < len(m.Content); i += 2 {
		name := m.Content[i].Value
		if _, dup := out[name]; dup {
			return nil, fmt.Errorf("segredos: chave %s repetida", name)
		}
		v, err := marshalValue(m.Content[i+1])
		if err != nil {
			return nil, fmt.Errorf("segredos: chave %s: valor inválido", name)
		}
		out[name] = v
	}
	return out, nil
}

// marshalValue serializa o valor de uma chave sozinho. Com alias (*x, <<:
// *x), cuja âncora pode estar em outra chave, o valor é resolvido antes:
// cada linha do banco precisa se bastar.
func marshalValue(n *yaml.Node) ([]byte, error) {
	if !hasAlias(n) {
		return yaml.Marshal(n)
	}
	var v any
	if err := n.Decode(&v); err != nil {
		return nil, err
	}
	return yaml.Marshal(v)
}

func hasAlias(n *yaml.Node) bool {
	if n.Kind == yaml.AliasNode {
		return true
	}
	return slices.ContainsFunc(n.Content, hasAlias)
}

// joinDoc remonta o documento a partir das chaves.
func joinDoc(parts map[string][]byte) ([]byte, error) {
	m := &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	for _, name := range sortedKeys(parts) {
		var v yaml.Node
		if err := yaml.Unmarshal(parts[name], &v); err != nil {
			return nil, fmt.Errorf("segredo %s: conteúdo inválido", name)
		}
		val := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!null", Value: ""}
		if len(v.Content) == 1 {
			val = v.Content[0]
		}
		m.Content = append(m.Content, &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: name}, val)
	}
	return yaml.Marshal(m)
}

func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}
