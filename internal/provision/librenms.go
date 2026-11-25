package provision

import (
	"context"
	"net/netip"

	"github.com/joaoartur-mk0/inet-palantir/internal/config"
	"github.com/joaoartur-mk0/inet-palantir/internal/model"
	"github.com/joaoartur-mk0/inet-palantir/internal/sources/librenms"
)

// LibreNMSRegistry é o MonitorRegistry sobre o cliente do LibreNMS (M3.3).
type LibreNMSRegistry struct{ C *librenms.Client }

var _ MonitorRegistry = LibreNMSRegistry{}

// Lookup acha o device pelo librenms_id ou, só sem ele, pelo IP de
// gerência. Um librenms_id que não existe mais não cai para o IP: o IP
// pode já ser de outro device; o device é cadastrado de novo.
func (l LibreNMSRegistry) Lookup(ctx context.Context, id int, ip netip.Addr) (LibreNMSState, int, error) {
	var d *librenms.Device
	var err error
	if id > 0 {
		if d, err = l.C.DeviceByID(ctx, id); err != nil {
			return LibreNMSAbsent, 0, err
		}
	}
	if id <= 0 && ip.IsValid() {
		if d, err = l.C.DeviceByIP(ctx, ip); err != nil {
			return LibreNMSAbsent, 0, err
		}
	}
	switch {
	case d == nil:
		return LibreNMSAbsent, 0, nil
	case bool(d.Disabled):
		return LibreNMSDisabled, int(d.ID), nil
	}
	return LibreNMSActive, int(d.ID), nil
}

// Address é o IP que o LibreNMS consulta para o device: o campo ip ou,
// sem ele, o hostname se for um IP; exists falso se o device não existe.
func (l LibreNMSRegistry) Address(ctx context.Context, id int) (netip.Addr, bool, error) {
	d, err := l.C.DeviceByID(ctx, id)
	if err != nil || d == nil {
		return netip.Addr{}, false, err
	}
	for _, v := range []string{string(d.IP), string(d.Hostname)} {
		if a, err := netip.ParseAddr(v); err == nil {
			return a.Unmap(), true, nil
		}
	}
	return netip.Addr{}, true, nil
}

// Ensure cadastra o device (add_device, sem force_add).
func (l LibreNMSRegistry) Ensure(ctx context.Context, d model.Device, snmp config.SNMPCredential, mode model.Mode) (int, error) {
	return l.C.AddDevice(ctx, d, snmp, mode)
}

// Enable reativa o device.
func (l LibreNMSRegistry) Enable(ctx context.Context, id int, mode model.Mode) error {
	return l.C.SetDisabled(ctx, id, false, mode)
}

// Disable desativa o device (decommissioning ou exclusão).
func (l LibreNMSRegistry) Disable(ctx context.Context, id int, mode model.Mode) error {
	return l.C.SetDisabled(ctx, id, true, mode)
}

// Remove apaga o device, só depois da carência (R8).
func (l LibreNMSRegistry) Remove(ctx context.Context, id int, mode model.Mode) error {
	return l.C.DeleteDevice(ctx, id, mode)
}
