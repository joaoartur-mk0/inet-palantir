package netbox

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"sync"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/netbox/nbapi"
)

// Cadastro base do palantir netbox-init (M2.5, emenda ao ADR 0006): o
// Palantir cria os objetos de catálogo de que a importação precisa (custom
// fields, tags, fabricantes, platforms e roles). Só cria: objeto existente
// não é alterado, e nada é apagado (R4). Sites e o usuário de serviço são
// manuais.

// Tipos de objeto do cadastro base.
const (
	BaseChoiceSet    = "choice_set"
	BaseCustomField  = "custom_field"
	BaseTag          = "tag"
	BaseManufacturer = "manufacturer"
	BasePlatform     = "platform"
	BaseRole         = "role"
)

// CustomFieldState é o que o netbox-init confere num custom field existente.
type CustomFieldState struct {
	Type        string
	ObjectTypes []string
	ChoiceSet   string
	Default     any
}

// BaseItem é um objeto do cadastro base existente. Parent é o slug do
// fabricante, nas platforms.
type BaseItem struct {
	ID           int
	Name, Parent string
}

// ChoiceSetState é um choice set existente e os valores dele (extra_choices).
type ChoiceSetState struct {
	ID      int
	Choices []string
}

// BaseState é o cadastro base atual do NetBox, por slug (por nome nos
// custom fields e choice sets).
type BaseState struct {
	CustomFields  map[string]CustomFieldState
	ChoiceSets    map[string]ChoiceSetState
	Tags          map[string]BaseItem
	Manufacturers map[string]BaseItem
	Platforms     map[string]BaseItem
	Roles         map[string]BaseItem
	Sites         map[string]BaseItem
}

// BaseState lê o cadastro base: as listas da importação mais custom fields
// e choice sets, ao mesmo tempo, dentro do limite do cliente (R12).
func (s *Store) BaseState(ctx context.Context) (*BaseState, error) {
	var (
		wg               sync.WaitGroup
		cat              model.Catalog
		fields           []nbapi.CustomField
		sets             []nbapi.CustomFieldChoiceSet
		errC, errF, errS error
	)
	wg.Go(func() { cat, errC = s.catalog(ctx, false) })
	wg.Go(func() {
		fields, errF = pages(ctx, "/api/extras/custom-fields/", func(ctx context.Context, limit, offset int) (listPage[nbapi.CustomField], error) {
			r, err := s.api.ExtrasCustomFieldsListWithResponse(ctx, &nbapi.ExtrasCustomFieldsListParams{Limit: &limit, Offset: &offset})
			if err != nil {
				return listPage[nbapi.CustomField]{}, err
			}
			if r.JSON200 == nil {
				return page[nbapi.CustomField](r.StatusCode(), r.Body, nil), nil
			}
			return page(r.StatusCode(), r.Body, paginated(r.JSON200.Count, r.JSON200.Results)), nil
		})
	})
	wg.Go(func() {
		sets, errS = pages(ctx, "/api/extras/custom-field-choice-sets/", func(ctx context.Context, limit, offset int) (listPage[nbapi.CustomFieldChoiceSet], error) {
			r, err := s.api.ExtrasCustomFieldChoiceSetsListWithResponse(ctx, &nbapi.ExtrasCustomFieldChoiceSetsListParams{Limit: &limit, Offset: &offset})
			if err != nil {
				return listPage[nbapi.CustomFieldChoiceSet]{}, err
			}
			if r.JSON200 == nil {
				return page[nbapi.CustomFieldChoiceSet](r.StatusCode(), r.Body, nil), nil
			}
			return page(r.StatusCode(), r.Body, paginated(r.JSON200.Count, r.JSON200.Results)), nil
		})
	})
	wg.Wait()
	if err := errors.Join(errC, errF, errS); err != nil {
		return nil, err
	}
	bySlug := func(items []model.CatalogItem) map[string]BaseItem {
		m := make(map[string]BaseItem, len(items))
		for _, it := range items {
			m[it.Slug] = BaseItem{ID: it.ID, Name: it.Name, Parent: it.Parent}
		}
		return m
	}
	st := &BaseState{
		CustomFields:  map[string]CustomFieldState{},
		ChoiceSets:    map[string]ChoiceSetState{},
		Tags:          bySlug(cat.Tags),
		Manufacturers: bySlug(cat.Manufacturers),
		Platforms:     bySlug(cat.Platforms),
		Roles:         bySlug(cat.Roles),
		Sites:         bySlug(cat.Sites),
	}
	for _, f := range fields {
		cf := CustomFieldState{ObjectTypes: slices.Sorted(slices.Values(f.ObjectTypes)), Default: f.Default}
		if f.Type.Value != nil {
			cf.Type = string(*f.Type.Value)
		}
		if f.ChoiceSet != nil {
			cf.ChoiceSet = f.ChoiceSet.Name
		}
		st.CustomFields[f.Name] = cf
	}
	for _, c := range sets {
		cs := ChoiceSetState{ID: int(deref(c.Id))}
		for _, pair := range c.ExtraChoices {
			if len(pair) > 0 {
				if v, ok := pair[0].(string); ok {
					cs.Choices = append(cs.Choices, v)
				}
			}
		}
		st.ChoiceSets[c.Name] = cs
	}
	return st, nil
}

// CreateBase cria um objeto do cadastro base e devolve o id. Em dry-run nada
// é enviado e o id é 0 (R2). Só POST: nenhum objeto existente é alterado.
func (s *Store) CreateBase(ctx context.Context, mode model.Mode, kind string, body map[string]any) (int, error) {
	c := s.api.ClientInterface
	var rt route[createFn]
	switch kind {
	case BaseChoiceSet:
		rt = route[createFn]{"/api/extras/custom-field-choice-sets/", c.ExtrasCustomFieldChoiceSetsCreateWithBody}
	case BaseCustomField:
		rt = route[createFn]{"/api/extras/custom-fields/", c.ExtrasCustomFieldsCreateWithBody}
	case BaseTag:
		rt = route[createFn]{"/api/extras/tags/", c.ExtrasTagsCreateWithBody}
	case BaseManufacturer:
		rt = route[createFn]{"/api/dcim/manufacturers/", c.DcimManufacturersCreateWithBody}
	case BasePlatform:
		rt = route[createFn]{"/api/dcim/platforms/", c.DcimPlatformsCreateWithBody}
	case BaseRole:
		rt = route[createFn]{"/api/dcim/device-roles/", c.DcimDeviceRolesCreateWithBody}
	default:
		return 0, fmt.Errorf("criar %s: %w", kind, ErrInvalidChange)
	}
	if err := mode.Validate(); err != nil {
		return 0, fmt.Errorf("criar %s: %w", kind, err)
	}
	if mode != model.Apply {
		return 0, nil
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return 0, fmt.Errorf("criar %s: montar o corpo: %w", kind, err)
	}
	return postCreate(ctx, rt, raw)
}
