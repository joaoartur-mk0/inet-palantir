# Token v2 de uso único do superusuário do NetBox local, para o palantir
# netbox-init criar o cadastro base (deploy/docker/netbox-init.sh). Roda com
# manage.py nbshell. Com ADMIN_TOKEN_REVOKE no ambiente, só apaga os tokens
# criados por este script.
#
# Imprime só a linha ADMIN-TOKEN=<valor>, lida pelo script que chama; o
# valor nunca é exibido no terminal.
import os

from users.models import Token, User

DESCRICAO = "palantir-local netbox-init (uso único)"

admin = User.objects.filter(is_superuser=True).order_by("pk").first()
if admin is None:
    raise SystemExit("o NetBox local não tem superusuário")
Token.objects.filter(user=admin, description=DESCRICAO).delete()
if not os.environ.get("ADMIN_TOKEN_REVOKE"):
    token = Token(user=admin, description=DESCRICAO, write_enabled=True)
    token.full_clean()
    token.save()
    print(f"ADMIN-TOKEN={token.get_auth_header_prefix().removeprefix('Bearer ')}{token.token}")
