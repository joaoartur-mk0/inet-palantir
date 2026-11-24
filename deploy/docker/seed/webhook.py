# Webhook do Palantir no NetBox local (make docker-base): em produção, o
# webhook e a event rule são criados à mão (docs/operacao/deploy-lxc.md).
# O segredo vem do ambiente (NETBOX_WEBHOOK_SECRET, lido do secrets.yaml
# local por netbox-webhook.sh), nunca impresso (R10).
#
# Roda dentro do contêiner do NetBox com `manage.py nbshell`. Idempotente.

import os

from core.models import ObjectType
from extras.models import EventRule, Webhook

secret = os.environ["NETBOX_WEBHOOK_SECRET"]

hook, _ = Webhook.objects.update_or_create(
    name="palantir",
    defaults=dict(
        payload_url="http://palantir:8080/api/v1/webhooks/netbox",
        http_method="POST",
        http_content_type="application/json",
        secret=secret,
        ssl_verification=False,
        body_template="",
        additional_headers="",
    ),
)

rule, _ = EventRule.objects.update_or_create(
    name="palantir-device",
    defaults=dict(
        enabled=True,
        event_types=["object_created", "object_updated", "object_deleted"],
        action_type="webhook",
        action_object_type=ObjectType.objects.get_for_model(Webhook),
        action_object_id=hook.pk,
    ),
)
rule.object_types.set([
    ObjectType.objects.get_by_natural_key("dcim", "device"),
    ObjectType.objects.get_by_natural_key("ipam", "ipaddress"),
])

print("webhook do palantir pronto")
