# Devices de exemplo do NetBox local (make docker-seed). Usa as tags, os
# fabricantes, as roles e as platforms que o palantir netbox-init cria no
# make docker-base (o make docker-up já roda); sem eles, para com uma
# mensagem.
#
# Idempotente: rodar de novo não duplica nada. Todos os dados são fictícios
# (IPs da faixa de documentação 192.0.2.0/24): site, quatro devices, duas
# VLANs e um cabo.

from core.models import ObjectType
from dcim.models import Cable, Device, DeviceRole, DeviceType, Interface, Manufacturer, Platform, Site
from extras.models import CustomField, Tag
from ipam.models import VLAN, IPAddress

def upsert(cls, lookup, **defaults):
    obj, _ = cls.objects.update_or_create(defaults=defaults, **lookup)
    return obj


# Cadastro criado pelo palantir netbox-init.
usados = (
    (Tag, "slug", ["monitorar"]),
    (Manufacturer, "slug", ["mikrotik", "huawei", "zte", "datacom"]),
    (DeviceRole, "slug", ["rb", "sw", "olt", "ptp"]),
    (Platform, "slug", ["routeros-v7", "huawei-vrp", "zte-titan", "datacom-dmos"]),
    (CustomField, "name", ["palantir_collect", "credential_profile", "link_source"]),
)
for model, campo, valores in usados:
    faltando = [v for v in valores if not model.objects.filter(**{campo: v}).exists()]
    if faltando:
        raise SystemExit(f"{model.__name__} ausente no NetBox local: {', '.join(faltando)}; rode make docker-base")
tag_monitorar = Tag.objects.get(slug="monitorar")
mikrotik, huawei, zte, datacom = (Manufacturer.objects.get(slug=s) for s in ("mikrotik", "huawei", "zte", "datacom"))
roles = {r.upper(): DeviceRole.objects.get(slug=r) for r in ("rb", "sw", "olt", "ptp")}
platforms = {p.slug: p for p in Platform.objects.all()}

site = upsert(Site, {"slug": "pop-centro"}, name="POP-CENTRO", status="active")

types = {
    "RB": upsert(DeviceType, {"slug": "rb-exemplo"}, manufacturer=mikrotik, model="RB Exemplo"),
    "SW": upsert(DeviceType, {"slug": "sw-exemplo"}, manufacturer=huawei, model="SW Exemplo"),
    "OLT": upsert(DeviceType, {"slug": "olt-exemplo"}, manufacturer=zte, model="OLT Exemplo"),
    "DM": upsert(DeviceType, {"slug": "dm-exemplo"}, manufacturer=datacom, model="DM Exemplo"),
}

# Devices de exemplo, cada um com interface de gerência e IP primário.
devices = [
    ("RB-CENTRO-01", "RB", "RB", "routeros-v7", "ether1", "192.0.2.1/24", "padrao-rb"),
    ("SW-CENTRO-01", "SW", "SW", "huawei-vrp", "Vlanif100", "192.0.2.2/24", "padrao-huawei"),
    ("OLT-CENTRO-01", "OLT", "OLT", "zte-titan", "mng1", "192.0.2.3/24", "padrao-zte"),
    ("SW-CENTRO-02", "SW", "DM", "datacom-dmos", "mgmt1", "192.0.2.4/24", "padrao-datacom"),
]
for name, role, dtype, platform, mgmt_if, address, profile in devices:
    device = upsert(Device, {"name": name, "site": site},
                    device_type=types[dtype], role=roles[role],
                    platform=platforms[platform], status="active")
    device.custom_field_data.update({"palantir_collect": "off", "credential_profile": profile})
    device.save()
    device.tags.add(tag_monitorar)

    iface = upsert(Interface, {"device": device, "name": mgmt_if}, type="virtual")
    ip = upsert(IPAddress, {"address": address},
                assigned_object_type=ObjectType.objects.get_for_model(Interface),
                assigned_object_id=iface.pk, status="active")
    if device.primary_ip4_id != ip.pk:
        device.primary_ip4 = ip
        device.save()

# VLANs e um enlace físico entre o switch e a RB, para o snapshot ter
# cabo, porta tagged e VLAN nativa (testes da 0.2).
vlan_gerencia = upsert(VLAN, {"vid": 100, "group": None, "site": None}, name="gerencia", status="active")
vlan_clientes = upsert(VLAN, {"vid": 200, "group": None, "site": None}, name="clientes", status="active")

sw = Device.objects.get(name="SW-CENTRO-01", site=site)
rb = Device.objects.get(name="RB-CENTRO-01", site=site)
sw_uplink = upsert(Interface, {"device": sw, "name": "GigabitEthernet0/0/1"}, type="1000base-t",
                   description="uplink RB-CENTRO-01", mode="tagged", untagged_vlan=vlan_gerencia)
sw_uplink.tagged_vlans.set([vlan_clientes])
rb_sfp = upsert(Interface, {"device": rb, "name": "sfp-sfpplus1"}, type="10gbase-x-sfpp",
                description="uplink SW-CENTRO-01")
if sw_uplink.cable is None and rb_sfp.cable is None:
    cable = Cable(a_terminations=[sw_uplink], b_terminations=[rb_sfp], status="connected")
    cable.custom_field_data["link_source"] = "lldp"
    cable.save()

print(f"seed concluído: {Device.objects.filter(site=site).count()} devices em {site.name}")
