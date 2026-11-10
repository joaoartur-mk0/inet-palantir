# Cria um token v2 do usuário de serviço palantir no NetBox local
# (make docker-token, via deploy/docker/netbox-token.sh). Roda com
# manage.py nbshell. Remove antes os tokens locais anteriores do mesmo
# usuário, criados por este script, para não acumular.
#
# Imprime só a linha PALANTIR-TOKEN=<valor>, lida pelo script que chama;
# o valor nunca é exibido no terminal.
from users.models import Token, User

DESCRICAO = "palantir-local (make docker-token)"

user = User.objects.get(username="palantir")
Token.objects.filter(user=user, description=DESCRICAO).delete()
token = Token(user=user, description=DESCRICAO, write_enabled=True)
token.full_clean()
token.save()
print(f"PALANTIR-TOKEN={token.get_auth_header_prefix().removeprefix('Bearer ')}{token.token}")
