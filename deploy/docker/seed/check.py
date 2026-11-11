# Conferência do seed usada por make docker-test (roda com manage.py nbshell).
from dcim.models import Device
from extras.models import CustomField

esperados = {"RB-CENTRO-01", "SW-CENTRO-01", "OLT-CENTRO-01", "SW-CENTRO-02"}
achados = set(
    Device.objects.filter(tags__slug="monitorar", primary_ip4__isnull=False, status="active")
    .values_list("name", flat=True)
)
faltando = esperados - achados
campos = set(CustomField.objects.values_list("name", flat=True))
campos_faltando = {"palantir_collect", "credential_profile", "librenms_id", "netdisco_ip", "last_seen", "firmware_version", "link_source"} - campos
if faltando or campos_faltando:
    print(f"SEED-FALHOU devices={sorted(faltando)} custom_fields={sorted(campos_faltando)}")
else:
    print("SEED-OK")
