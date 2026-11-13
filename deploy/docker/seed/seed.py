# Cadastro base e devices de exemplo do NetBox local (make docker-seed).
#
# Roda dentro do contêiner do NetBox com `manage.py nbshell`, que já importa
# os modelos. Idempotente: rodar de novo não duplica nada. Todos os dados são
# fictícios (IPs da faixa de documentação 192.0.2.0/24).
#
# Seed mínimo até o cadastro base da concepção (seção 9.1) estar no
# repositório: site, roles, platforms, tags, custom fields, quatro devices,
# duas VLANs, um cabo e a permissão de leitura do usuário de serviço.

from django.contrib.auth import get_user_model

from core.models import ObjectType
from dcim.models import Cable, Device, DeviceRole, DeviceType, Interface, Manufacturer, Platform, Site
from extras.models import CustomField, CustomFieldChoiceSet, Tag
from ipam.models import VLAN, IPAddress
from users.models import ObjectPermission


def upsert(cls, lookup, **defaults):
    obj, _ = cls.objects.update_or_create(defaults=defaults, **lookup)
    return obj


# Usuário de serviço do Palantir (webhooks dele são ignorados, R6).
User = get_user_model()
palantir_user, created = User.objects.get_or_create(username="palantir")
if created:
    palantir_user.set_unusable_password()
    palantir_user.save()

# Permissão de leitura do usuário de serviço (IntendedStore.Snapshot).
leitura = upsert(ObjectPermission, {"name": "palantir-leitura"}, actions=["view"], enabled=True,
                 description="Leitura do cadastro pelo Palantir")
leitura.object_types.set([
    ObjectType.objects.get_by_natural_key(app, model) for app, model in [
        ("dcim", "device"), ("dcim", "interface"), ("dcim", "cable"), ("dcim", "site"),
        ("dcim", "devicerole"), ("dcim", "platform"), ("dcim", "devicetype"), ("dcim", "manufacturer"),
        ("ipam", "ipaddress"), ("ipam", "vlan"), ("ipam", "vlangroup"), ("ipam", "prefix"),
        ("extras", "customfield"), ("extras", "tag"),
    ]
])
leitura.users.add(palantir_user)

# Escrita da importação automática (0.3, ADR 0006): criar e alterar, nunca
# excluir (R4).
escrita = upsert(ObjectPermission, {"name": "palantir-importacao"}, actions=["add", "change"], enabled=True,
                 description="Importação automática do Palantir (sem exclusão)")
escrita.object_types.set([
    ObjectType.objects.get_by_natural_key(app, model) for app, model in [
        ("dcim", "device"), ("dcim", "interface"), ("dcim", "cable"), ("dcim", "platform"),
        ("dcim", "devicetype"), ("dcim", "manufacturer"), ("ipam", "ipaddress"), ("ipam", "vlan"),
        ("extras", "tag"),
    ]
])
escrita.users.add(palantir_user)

# Tags.
tag_monitorar = upsert(Tag, {"slug": "monitorar"}, name="monitorar", color="4caf50",
                       description="Provisionar no LibreNMS e no Netdisco (R7)")
upsert(Tag, {"slug": "importado-v1"}, name="importado-v1", color="9e9e9e",
       description="Criado pela importação inicial do Palantir")
upsert(Tag, {"slug": "porta-inativa"}, name="porta-inativa", color="ff9800",
       description="Porta com estado operacional desativado; gerida pelo Palantir (ADR 0006)")

# Custom fields.
device_type = ObjectType.objects.get_for_model(Device)
cable_type = ObjectType.objects.get_for_model(Cable)

collect_choices = upsert(CustomFieldChoiceSet, {"name": "palantir_collect"},
                         extra_choices=[["off", "off"], ["api", "api"], ["ssh", "ssh"]])
link_choices = upsert(CustomFieldChoiceSet, {"name": "link_source"},
                      extra_choices=[["lldp", "lldp"], ["cdp", "cdp"], ["mndp", "mndp"],
                                     ["descricao", "descricao"], ["manual", "manual"]])

custom_fields = [
    ("palantir_collect", "Coleta direta do Palantir", "select", collect_choices, "off", device_type),
    ("credential_profile", "Perfil de credenciais", "text", None, None, device_type),
    ("librenms_id", "ID no LibreNMS", "integer", None, None, device_type),
    ("netdisco_ip", "IP no Netdisco", "text", None, None, device_type),
    ("last_seen", "Visto pela última vez", "datetime", None, None, device_type),
    ("firmware_version", "Versão de firmware", "text", None, None, device_type),
    ("link_source", "Origem do enlace", "select", link_choices, None, cable_type),
]
for name, label, cf_type, choice_set, default, object_type in custom_fields:
    cf = upsert(CustomField, {"name": name}, label=label, type=cf_type,
                choice_set=choice_set, default=default)
    cf.object_types.set([object_type])

# Site, fabricantes, tipos, roles e platforms.
site = upsert(Site, {"slug": "pop-centro"}, name="POP-CENTRO", status="active")

mikrotik = upsert(Manufacturer, {"slug": "mikrotik"}, name="MikroTik")
huawei = upsert(Manufacturer, {"slug": "huawei"}, name="Huawei")
zte = upsert(Manufacturer, {"slug": "zte"}, name="ZTE")
datacom = upsert(Manufacturer, {"slug": "datacom"}, name="Datacom")

types = {
    "RB": upsert(DeviceType, {"slug": "rb-exemplo"}, manufacturer=mikrotik, model="RB Exemplo"),
    "SW": upsert(DeviceType, {"slug": "sw-exemplo"}, manufacturer=huawei, model="SW Exemplo"),
    "OLT": upsert(DeviceType, {"slug": "olt-exemplo"}, manufacturer=zte, model="OLT Exemplo"),
    "DM": upsert(DeviceType, {"slug": "dm-exemplo"}, manufacturer=datacom, model="DM Exemplo"),
}

roles = {
    "RB": upsert(DeviceRole, {"slug": "rb"}, name="RB", color="2196f3"),
    "SW": upsert(DeviceRole, {"slug": "sw"}, name="SW", color="ff9800"),
    "OLT": upsert(DeviceRole, {"slug": "olt"}, name="OLT", color="9c27b0"),
    "PTP": upsert(DeviceRole, {"slug": "ptp"}, name="PTP", color="607d8b"),
}

platforms = {
    "routeros-v6": upsert(Platform, {"slug": "routeros-v6"}, name="routeros-v6", manufacturer=mikrotik),
    "routeros-v7": upsert(Platform, {"slug": "routeros-v7"}, name="routeros-v7", manufacturer=mikrotik),
    "huawei-vrp": upsert(Platform, {"slug": "huawei-vrp"}, name="huawei-vrp", manufacturer=huawei),
    "zte-zxan": upsert(Platform, {"slug": "zte-zxan"}, name="zte-zxan", manufacturer=zte),
    "zte-titan": upsert(Platform, {"slug": "zte-titan"}, name="zte-titan", manufacturer=zte),
    "datacom-dmos": upsert(Platform, {"slug": "datacom-dmos"}, name="datacom-dmos", manufacturer=datacom),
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
