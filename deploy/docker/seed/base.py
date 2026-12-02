# Usuário de serviço do NetBox local (make docker-base, que o make docker-up
# já roda): o usuário palantir e as permissões dele, que em produção são
# criados à mão (docs/operacao/deploy-lxc.md). O resto do cadastro base
# (custom fields, tags, fabricantes, platforms e roles) vem do palantir
# netbox-init, que o make docker-base roda em seguida.
#
# Roda dentro do contêiner do NetBox com `manage.py nbshell`, que já importa
# os modelos. Idempotente: rodar de novo não duplica nada.

from django.contrib.auth import get_user_model

from core.models import ObjectType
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
        ("extras", "customfield"), ("extras", "tag"), ("extras", "journalentry"),
        ("dcim", "cablebundle"), ("wireless", "wirelesslink"),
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
        ("extras", "tag"), ("dcim", "cablebundle"), ("wireless", "wirelesslink"),
    ]
])
escrita.users.add(palantir_user)

# Journal do device (0.4): o post_provision_check registra o resultado.
# Só criar.
journal = upsert(ObjectPermission, {"name": "palantir-journal"}, actions=["add"], enabled=True,
                 description="Registro do provisionamento no journal do device")
journal.object_types.set([ObjectType.objects.get_by_natural_key("extras", "journalentry")])
journal.users.add(palantir_user)

print("usuário palantir e permissões prontos")
