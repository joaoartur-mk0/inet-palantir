# Device de teste do provisionamento (make docker-test, deploy/docker/smoke.sh):
# SW-PROV-01, active, com IP primário, platform, tag monitorar e
# credential_profile, pronto para a tabela 3.3. Criado pelo ORM, que não
# dispara webhook; o smoke.sh dispara o evento por um PATCH na API.
#
# Roda com manage.py nbshell. Idempotente. Imprime DEVICE-ID=<id>.
from dcim.models import Device, DeviceRole, DeviceType, Interface, Platform, Site
from extras.models import Tag
from ipam.models import IPAddress

site = Site.objects.get(slug="pop-centro")
role = DeviceRole.objects.get(slug="sw")
platform = Platform.objects.get(slug="huawei-vrp")
dtype = DeviceType.objects.filter(manufacturer=platform.manufacturer).order_by("pk").first() or DeviceType.objects.order_by("pk").first()

dev, _ = Device.objects.get_or_create(
    name="SW-PROV-01",
    defaults=dict(site=site, role=role, device_type=dtype, platform=platform, status="active"),
)
dev.status = "active"
dev.platform = platform
dev.custom_field_data["credential_profile"] = "padrao-huawei"
dev.save()
dev.tags.add(Tag.objects.get(slug="monitorar"))

iface, _ = Interface.objects.get_or_create(device=dev, name="MEth0/0/1", defaults=dict(type="1000base-t"))
ip, _ = IPAddress.objects.get_or_create(
    address="192.0.2.250/24",
    defaults=dict(assigned_object=iface, status="active"),
)
if ip.assigned_object != iface:
    ip.assigned_object = iface
    ip.save()
if dev.primary_ip4_id != ip.pk:
    dev.primary_ip4 = ip
    dev.save()

print(f"DEVICE-ID={dev.pk}")
