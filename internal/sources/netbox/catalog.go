package netbox

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"sync"

	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/netbox/nbapi"
)

// SnapshotForImport é o Snapshot completo mais o cadastro base (sites,
// roles, fabricantes, device types, platforms e tags), que a importação
// precisa para gravar. É sempre completo: o device casa pelo IP com
// qualquer nome, e IPs e cabos fora do escopo não podem ser duplicados.
func (s *Store) SnapshotForImport(ctx context.Context) (*model.Intended, error) {
	// Snapshot e cadastro base não dependem um do outro: ao mesmo tempo,
	// dentro do limite de requisições do cliente (R12).
	var (
		wg      sync.WaitGroup
		out     *model.Intended
		cat     model.Catalog
		noBund  bool
		errSnap error
		errCat  error
	)
	wg.Go(func() { out, errSnap = s.Snapshot(ctx) })
	wg.Go(func() { cat, noBund, errCat = s.catalogWithBundles(ctx) })
	wg.Wait()
	if err := errors.Join(errSnap, errCat); err != nil {
		return nil, err
	}
	out.Catalog = cat
	if noBund {
		out.Unreadable = append(out.Unreadable, UnreadableBundles)
	}
	return out, nil
}

// catalog lê as listas do cadastro base ao mesmo tempo, dentro do limite de
// requisições do cliente (netbox.concurrency, R12).
// Sem withDeviceTypes (netbox-init), a lista de device types não é lida.
func (s *Store) catalog(ctx context.Context, withDeviceTypes bool) (model.Catalog, error) {
	var (
		wg   sync.WaitGroup
		cat  model.Catalog
		errs [6]error
	)
	wg.Go(func() { cat.Sites, errs[0] = s.sites(ctx) })
	wg.Go(func() { cat.Roles, errs[1] = s.roles(ctx) })
	wg.Go(func() {
		cat.Manufacturers, errs[2] = catalogList(ctx, "/api/dcim/manufacturers/", func(ctx context.Context, limit, offset int) (listPage[nbapi.Manufacturer], error) {
			r, err := s.api.DcimManufacturersListWithResponse(ctx, &nbapi.DcimManufacturersListParams{Limit: &limit, Offset: &offset})
			if err != nil {
				return listPage[nbapi.Manufacturer]{}, err
			}
			if r.JSON200 == nil {
				return page[nbapi.Manufacturer](r.StatusCode(), r.Body, nil), nil
			}
			return page(r.StatusCode(), r.Body, paginated(r.JSON200.Count, r.JSON200.Results)), nil
		}, func(v nbapi.Manufacturer) model.CatalogItem {
			return model.CatalogItem{ID: int(deref(v.Id)), Slug: v.Slug, Name: v.Name}
		})
	})
	wg.Go(func() {
		if !withDeviceTypes {
			return
		}
		cat.DeviceTypes, errs[3] = catalogList(ctx, "/api/dcim/device-types/", func(ctx context.Context, limit, offset int) (listPage[nbapi.DeviceType], error) {
			r, err := s.api.DcimDeviceTypesListWithResponse(ctx, &nbapi.DcimDeviceTypesListParams{Limit: &limit, Offset: &offset})
			if err != nil {
				return listPage[nbapi.DeviceType]{}, err
			}
			if r.JSON200 == nil {
				return page[nbapi.DeviceType](r.StatusCode(), r.Body, nil), nil
			}
			return page(r.StatusCode(), r.Body, paginated(r.JSON200.Count, r.JSON200.Results)), nil
		}, func(v nbapi.DeviceType) model.CatalogItem {
			return model.CatalogItem{ID: int(deref(v.Id)), Slug: v.Slug, Name: v.Model, Parent: v.Manufacturer.Slug}
		})
	})
	wg.Go(func() {
		cat.Platforms, errs[4] = catalogList(ctx, "/api/dcim/platforms/", func(ctx context.Context, limit, offset int) (listPage[nbapi.Platform], error) {
			r, err := s.api.DcimPlatformsListWithResponse(ctx, &nbapi.DcimPlatformsListParams{Limit: &limit, Offset: &offset})
			if err != nil {
				return listPage[nbapi.Platform]{}, err
			}
			if r.JSON200 == nil {
				return page[nbapi.Platform](r.StatusCode(), r.Body, nil), nil
			}
			return page(r.StatusCode(), r.Body, paginated(r.JSON200.Count, r.JSON200.Results)), nil
		}, func(v nbapi.Platform) model.CatalogItem {
			it := model.CatalogItem{ID: int(deref(v.Id)), Slug: v.Slug, Name: v.Name}
			if v.Manufacturer != nil {
				it.Parent = v.Manufacturer.Slug // fabricante da platform
			}
			return it
		})
	})
	wg.Go(func() {
		cat.Tags, errs[5] = catalogList(ctx, "/api/extras/tags/", func(ctx context.Context, limit, offset int) (listPage[nbapi.Tag], error) {
			r, err := s.api.ExtrasTagsListWithResponse(ctx, &nbapi.ExtrasTagsListParams{Limit: &limit, Offset: &offset})
			if err != nil {
				return listPage[nbapi.Tag]{}, err
			}
			if r.JSON200 == nil {
				return page[nbapi.Tag](r.StatusCode(), r.Body, nil), nil
			}
			return page(r.StatusCode(), r.Body, paginated(r.JSON200.Count, r.JSON200.Results)), nil
		}, func(v nbapi.Tag) model.CatalogItem {
			return model.CatalogItem{ID: int(deref(v.Id)), Slug: v.Slug, Name: v.Name}
		})
	})
	wg.Wait()
	if err := errors.Join(errs[:6]...); err != nil {
		return model.Catalog{}, err
	}
	return cat, nil
}

func catalogList[T any](ctx context.Context, op string, get func(ctx context.Context, limit, offset int) (listPage[T], error),
	conv func(T) model.CatalogItem) ([]model.CatalogItem, error) {
	all, err := pages(ctx, op, get)
	if err != nil {
		return nil, err
	}
	out := make([]model.CatalogItem, 0, len(all))
	for _, v := range all {
		out = append(out, conv(v))
	}
	slices.SortFunc(out, func(a, b model.CatalogItem) int { return cmp.Compare(a.Slug, b.Slug) })
	return out, nil
}

func (s *Store) sites(ctx context.Context) ([]model.CatalogItem, error) {
	return catalogList(ctx, "/api/dcim/sites/", func(ctx context.Context, limit, offset int) (listPage[nbapi.Site], error) {
		r, err := s.api.DcimSitesListWithResponse(ctx, &nbapi.DcimSitesListParams{Limit: &limit, Offset: &offset})
		if err != nil {
			return listPage[nbapi.Site]{}, err
		}
		if r.JSON200 == nil {
			return page[nbapi.Site](r.StatusCode(), r.Body, nil), nil
		}
		return page(r.StatusCode(), r.Body, paginated(r.JSON200.Count, r.JSON200.Results)), nil
	}, func(v nbapi.Site) model.CatalogItem {
		return model.CatalogItem{ID: int(deref(v.Id)), Slug: v.Slug, Name: v.Name}
	})
}

func (s *Store) roles(ctx context.Context) ([]model.CatalogItem, error) {
	return catalogList(ctx, "/api/dcim/device-roles/", func(ctx context.Context, limit, offset int) (listPage[nbapi.DeviceRole], error) {
		r, err := s.api.DcimDeviceRolesListWithResponse(ctx, &nbapi.DcimDeviceRolesListParams{Limit: &limit, Offset: &offset})
		if err != nil {
			return listPage[nbapi.DeviceRole]{}, err
		}
		if r.JSON200 == nil {
			return page[nbapi.DeviceRole](r.StatusCode(), r.Body, nil), nil
		}
		return page(r.StatusCode(), r.Body, paginated(r.JSON200.Count, r.JSON200.Results)), nil
	}, func(v nbapi.DeviceRole) model.CatalogItem {
		return model.CatalogItem{ID: int(deref(v.Id)), Slug: v.Slug, Name: v.Name}
	})
}

// Catalog lê o cadastro base sem os device types, para o cadastro de
// devices pelo portal (M4.8). Só lê.
func (s *Store) Catalog(ctx context.Context) (model.Catalog, error) {
	return s.catalog(ctx, false)
}

// SitesAndRoles lista só os sites e as roles de device do NetBox, por
// slug, para a escolha do approver no portal (M4.3). Só lê.
func (s *Store) SitesAndRoles(ctx context.Context) (sites, roles []model.CatalogItem, err error) {
	var errS, errR error
	var wg sync.WaitGroup
	wg.Go(func() { sites, errS = s.sites(ctx) })
	wg.Go(func() { roles, errR = s.roles(ctx) })
	wg.Wait()
	if err := errors.Join(errS, errR); err != nil {
		return nil, nil, err
	}
	return sites, roles, nil
}

// catalogWithBundles é o catálogo da importação, com os bundles de cabos
// (M4.7). Sem acesso aos bundles (403/404), noBundles e o resto segue.
func (s *Store) catalogWithBundles(ctx context.Context) (cat model.Catalog, noBundles bool, err error) {
	var (
		wg      sync.WaitGroup
		bundles []model.CatalogItem
		errB    error
	)
	wg.Go(func() { cat, err = s.catalog(ctx, true) })
	wg.Go(func() {
		bundles, errB = catalogList(ctx, "/api/dcim/cable-bundles/", func(ctx context.Context, limit, offset int) (listPage[nbapi.CableBundle], error) {
			r, err := s.api.DcimCableBundlesListWithResponse(ctx, &nbapi.DcimCableBundlesListParams{Limit: &limit, Offset: &offset})
			if err != nil {
				return listPage[nbapi.CableBundle]{}, err
			}
			if r.JSON200 == nil {
				return page[nbapi.CableBundle](r.StatusCode(), r.Body, nil), nil
			}
			return page(r.StatusCode(), r.Body, paginated(r.JSON200.Count, r.JSON200.Results)), nil
		}, func(v nbapi.CableBundle) model.CatalogItem {
			return model.CatalogItem{ID: int(deref(v.Id)), Slug: v.Name, Name: v.Name}
		})
	})
	wg.Wait()
	if err != nil {
		return cat, false, err
	}
	if optionalMissing(errB) {
		s.log.WarnContext(ctx, "netbox: sem acesso aos cable bundles; o ciclo segue sem eles (dê permissão de leitura e criação de cable bundle ao token)", "erro", errB.Error())
		return cat, true, nil
	}
	if errB != nil {
		return cat, false, errB
	}
	cat.CableBundles = bundles
	return cat, false, nil
}

// OptionalAccess devolve as listas opcionais (wireless links e cable
// bundles, M4.7) que o token não pode ler: o ciclo segue sem elas, e o
// palantir check avisa. Só lê, uma página de um item de cada.
func (s *Store) OptionalAccess(ctx context.Context) []string {
	one := 1
	var out []string
	if _, err := pages(ctx, "/api/wireless/wireless-links/", func(ctx context.Context, _, offset int) (listPage[nbapi.WirelessLink], error) {
		r, err := s.api.WirelessWirelessLinksListWithResponse(ctx, &nbapi.WirelessWirelessLinksListParams{Limit: &one, Offset: &offset})
		if err != nil {
			return listPage[nbapi.WirelessLink]{}, err
		}
		if r.JSON200 == nil {
			return page[nbapi.WirelessLink](r.StatusCode(), r.Body, nil), nil
		}
		return page(r.StatusCode(), r.Body, paginated(len(r.JSON200.Results), r.JSON200.Results)), nil
	}); optionalMissing(err) {
		out = append(out, UnreadableWireless)
	}
	if _, err := pages(ctx, "/api/dcim/cable-bundles/", func(ctx context.Context, _, offset int) (listPage[nbapi.CableBundle], error) {
		r, err := s.api.DcimCableBundlesListWithResponse(ctx, &nbapi.DcimCableBundlesListParams{Limit: &one, Offset: &offset})
		if err != nil {
			return listPage[nbapi.CableBundle]{}, err
		}
		if r.JSON200 == nil {
			return page[nbapi.CableBundle](r.StatusCode(), r.Body, nil), nil
		}
		return page(r.StatusCode(), r.Body, paginated(len(r.JSON200.Results), r.JSON200.Results)), nil
	}); optionalMissing(err) {
		out = append(out, UnreadableBundles)
	}
	return out
}
