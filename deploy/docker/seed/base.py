# Cadastro base do NetBox local (make docker-base, que o make docker-up já
# roda): usuário de serviço palantir e suas permissões, tags, custom
# fields, fabricantes, roles e platforms. Sem site nem device: com ele o
# NetBox fica pronto para o palantir import trazer a rede das fontes.
#
# Roda dentro do contêiner do NetBox com `manage.py nbshell`, que já importa
# os modelos. Idempotente: rodar de novo não duplica nada.

from django.contrib.auth import get_user_model

from core.models import ObjectType
from dcim.models import Cable, Device, DeviceRole, Manufacturer, Platform
from extras.models import CustomField, CustomFieldChoiceSet, Tag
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

# Fabricantes, roles e platforms usados pelas regras de importação.
mikrotik = upsert(Manufacturer, {"slug": "mikrotik"}, name="MikroTik")
huawei = upsert(Manufacturer, {"slug": "huawei"}, name="Huawei")
zte = upsert(Manufacturer, {"slug": "zte"}, name="ZTE")
datacom = upsert(Manufacturer, {"slug": "datacom"}, name="Datacom")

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

print("cadastro base concluído")
