#!/usr/bin/env bash
# Roteiro de ponta a ponta do ambiente local (make docker-test): saúde do
# serviço, idempotência da migração, cadastro do seed, coleta (só leitura)
# do Netdisco, do LibreNMS e do NetBox e importação automática no NetBox
# local (dry-run, apply e reaplicação sem mudanças), reconcile,
# provisionamento, portal (viewer e approver), decisões sobre pendências,
# cadastro de devices pelo portal, inventário de provisionamento, mapa
# físico, VLANs, exportação e resumo diário.
set -euo pipefail
cd "$(dirname "$0")"
compose=(docker compose -f docker-compose.yml)
falhas=0
ok()    { echo "ok    $1"; }
falha() { echo "FALHA $1"; falhas=$((falhas + 1)); }

./wait-ready.sh 300

code=$(curl -s -o /dev/null -w '%{http_code}' http://127.0.0.1:8080/healthz)
[ "$code" = 200 ] && ok "/healthz 200" || falha "/healthz respondeu $code"

ready=$(curl -s http://127.0.0.1:8080/readyz)
for c in database netbox netdisco librenms; do
  echo "$ready" | grep -q "\"$c\":{\"ok\":true" && ok "/readyz $c" || falha "/readyz $c: $ready"
done

out=$("${compose[@]}" run --rm -T palantir-migrate 2>&1)
echo "$out" | grep -q '"atualizado":true' && ok "migrate idempotente" || falha "migrate: $out"

versao=$("${compose[@]}" exec -T palantir palantir --version)
echo "$versao" | grep -q "palantir $(cat ../../VERSION)" && ok "versão: $versao" || falha "versão: $versao"

seed=$("${compose[@]}" exec -T netbox /opt/netbox/venv/bin/python /opt/netbox/netbox/manage.py nbshell -c "$(cat seed/check.py)" 2>&1)
echo "$seed" | grep -q SEED-OK && ok "seed do NetBox" || falha "seed: $(echo "$seed" | grep SEED || echo "$seed" | tail -5)"

collect=("${compose[@]}" exec -T palantir palantir collect --config /etc/inet-palantir/config.yaml --secrets /etc/inet-palantir/secrets.yaml)
c1=$("${collect[@]}" 2>/dev/null) && c2=$("${collect[@]}" 2>/dev/null)
if [ -n "$c1" ] && [ "$c1" = "$c2" ]; then
  ok "collect: $(echo "$c1" | head -1)"
else
  falha "collect falhou ou mudou entre duas execuções: $(echo "$c1" | head -3)"
fi
echo "$c1" | grep -q "^Falhas: 0" && ok "collect sem falhas por device" || falha "collect: $(echo "$c1" | grep -A3 '^Falhas')"

# Falha na leitura vira contagem vazia e aparece como FALHA, em vez de
# encerrar o roteiro em silêncio (set -e).
nb_devices() { { "${collect[@]}" --source netbox 2>/dev/null || true; } | sed -n 's/^NetBox: \([0-9]*\) devices.*/\1/p'; }
antes=$(nb_devices)
[ "${antes:-0}" -ge 4 ] && ok "collect netbox: $antes devices" || falha "collect netbox: '$antes' devices"

# Importação (ADR 0006). Só no NetBox local; o perfil de laboratório lê as
# fontes reais, mas grava apenas aqui.
imp=("${compose[@]}" exec -T palantir palantir import --config /etc/inet-palantir/config.yaml --secrets /etc/inet-palantir/secrets.yaml)
dry=$("${imp[@]}" 2>/dev/null) && echo "$dry" | grep -q "Dry-run: nada foi gravado" \
  && ok "import dry-run" || falha "import dry-run: $(echo "$dry" | tail -5)"
[ "$(nb_devices)" = "$antes" ] && ok "dry-run não gravou (R2)" || falha "dry-run mudou o NetBox"

# Execuções da importação no banco do Palantir (ADR 0007): o dry-run também
# registra a execução e as linhas, e o import report gera os CSVs de novo.
runs_db() { "${compose[@]}" exec -T palantir-db psql -U palantir -d palantir -tAc "$1" 2>/dev/null || echo erro; }
run_id=$(echo "$dry" | sed -n 's/^Execução registrada: #\([0-9]*\)$/\1/p')
linhas=$(runs_db "SELECT count(*) FROM import_rows WHERE run_id = ${run_id:-0}")
[ -n "$run_id" ] && [ "${linhas:-0}" -gt 0 ] 2>/dev/null \
  && ok "execução #$run_id registrada em dry-run: $linhas linhas" || falha "execução não registrada: '$run_id' '$linhas'"
if [ -n "$run_id" ]; then
  rep=$("${compose[@]}" exec -T palantir palantir import report --config /etc/inet-palantir/config.yaml --secrets /etc/inet-palantir/secrets.yaml \
    --run "$run_id" --out /tmp/palantir-report 2>&1) && echo "$rep" | grep -q "^Execução #$run_id .*: $linhas linhas$" \
    && ok "import report da execução #$run_id" || falha "import report: $(echo "$rep" | tail -3)"
else
  falha "import report: sem número de execução"
fi

ap=$("${imp[@]}" --apply 2>/dev/null) && echo "$ap" | grep -q "Não gravadas: 0" \
  && ok "import --apply: $(echo "$ap" | grep -c . ) linhas de resumo" || falha "import --apply: $(echo "$ap" | grep -A5 'Gravadas' | head -12)"
depois=$(nb_devices)
[ "${depois:-0}" -ge "$antes" ] && ok "nada apagado (R4): $antes -> $depois devices" || falha "devices caíram: $antes -> $depois"

again=$("${imp[@]}" --apply 2>/dev/null) && echo "$again" | grep -q "nada a mudar" \
  && ok "reimportar não muda nada (R3)" || falha "reimportar mudou: $(echo "$again" | sed -n '3,15p')"

# Reconcile (M4.1): o mesmo ciclo, no modo modes.reconcile; depois do
# import --apply, nada a mudar (R3), e a execução fica com o gatilho manual.
rec=$("${compose[@]}" exec -T palantir palantir reconcile --dry-run --config /etc/inet-palantir/config.yaml --secrets /etc/inet-palantir/secrets.yaml 2>/dev/null)
rec_id=$(echo "$rec" | sed -n 's/^Execução registrada: #\([0-9]*\)$/\1/p')
gatilho=$(runs_db "SELECT trigger FROM import_runs WHERE id = ${rec_id:-0}")
echo "$rec" | grep -q "nada a mudar" && [ "$gatilho" = "reconcile-manual" ] \
  && ok "reconcile dry-run: nada a mudar, execução #$rec_id ($gatilho)" || falha "reconcile: '$gatilho' $(echo "$rec" | sed -n '1,12p')"

# Caminhos de VLAN (M6.1): o ciclo completo grava vlan_paths (também em
# dry-run, é o banco do Palantir), e o palantir vlanpath dá a mesma saída
# em duas leituras (R3).
caminhos=$(runs_db "SELECT count(*) FROM vlan_paths")
[ "${caminhos:-0}" -gt 0 ] 2>/dev/null && ok "caminhos de VLAN gravados pelo ciclo: $caminhos" || falha "vlan_paths vazia: '$caminhos'"
vlanpath=("${compose[@]}" exec -T palantir palantir vlanpath --config /etc/inet-palantir/config.yaml --secrets /etc/inet-palantir/secrets.yaml)
v1=$("${vlanpath[@]}" 2>/dev/null) && v2=$("${vlanpath[@]}" 2>/dev/null)
if [ -n "$v1" ] && [ "$v1" = "$v2" ]; then
  ok "vlanpath: $(echo "$v1" | grep -c '^VLAN ') VLANs, mesma saída nas duas leituras"
else
  falha "vlanpath falhou ou mudou entre duas leituras: $(echo "$v1" | head -3)"
fi
# Findings de VLAN (M6.2): o mesmo ciclo abre os vlan_* (origem vlanpath).
fvlan=$(runs_db "SELECT count(*) FROM findings WHERE resolved_at IS NULL AND kind LIKE 'vlan\_%' AND detail->>'origem' = 'vlanpath'")
[ "${fvlan:-0}" -gt 0 ] 2>/dev/null && ok "findings de VLAN abertos pelo ciclo: $fvlan" || falha "nenhum finding de VLAN aberto: '$fvlan'"

# Provisionamento (0.4): o webhook real do NetBox local chega ao Palantir,
# vira netbox_event e provision_device, e cada ação fica em
# provisioning_log. Com modes.provision: dry-run (padrão), nada é gravado
# no Netdisco nem no LibreNMS (R2); apply com env: local só é aceito contra
# os fakes (config.Validate).
psql=("${compose[@]}" exec -T palantir-db psql -U palantir -d palantir -tAc)
nbshell=("${compose[@]}" exec -T netbox /opt/netbox/venv/bin/python /opt/netbox/netbox/manage.py nbshell)

proprios=$("${psql[@]}" "SELECT count(*) FROM webhook_events WHERE username = 'palantir' AND NOT ignored" 2>/dev/null || echo erro)
[ "$proprios" = 0 ] && ok "webhooks do próprio Palantir ignorados (R6)" || falha "webhooks do palantir não ignorados: $proprios"

dev=$("${nbshell[@]}" -c "$(cat seed/provision_device.py)" 2>&1 | sed -n 's/^DEVICE-ID=//p')
if [[ "$dev" =~ ^[0-9]+$ ]]; then
  revoke() { "${compose[@]}" exec -T -e ADMIN_TOKEN_REVOKE=1 netbox /opt/netbox/venv/bin/python /opt/netbox/netbox/manage.py nbshell -c "$(cat seed/admin_token.py)" >/dev/null 2>&1 || true; }
  trap revoke EXIT
  tok=$("${nbshell[@]}" -c "$(cat seed/admin_token.py)" 2>&1 | sed -n 's/^ADMIN-TOKEN=//p')
  inicio=$("${psql[@]}" "SELECT now()")
  # O token vai pela configuração do curl na entrada padrão, nunca na
  # linha de comando (R10).
  code=$(printf 'header = "Authorization: Bearer %s"\n' "$tok" | curl -s -o /dev/null -w '%{http_code}' -K - \
    -X PATCH -H 'Content-Type: application/json' \
    -d "{\"description\": \"docker-test $(date +%s)\"}" "http://127.0.0.1:8000/api/dcim/devices/$dev/")
  [ "$code" = 200 ] && ok "evento de device no NetBox local" || falha "PATCH do device de teste: HTTP $code"

  # O provision_device espera 30 s para juntar eventos do mesmo device.
  linhas=""
  concluido=0
  for _ in $(seq 1 45); do
    concluido=$("${psql[@]}" "SELECT count(*) FROM river_job WHERE kind = 'provision_device' AND state = 'completed' AND (args->>'netbox_id')::int = $dev AND created_at >= '$inicio'" 2>/dev/null || echo 0)
    [ "${concluido:-0}" -ge 1 ] && break
    sleep 2
  done
  linhas=$("${psql[@]}" "SELECT target || ':' || action || ':' || result FROM provisioning_log WHERE netbox_id = $dev AND created_at >= '$inicio' ORDER BY id" 2>/dev/null || true)
  evento=$("${psql[@]}" "SELECT count(*) FROM webhook_events WHERE object_id = $dev AND model = 'dcim.device' AND NOT ignored AND received_at >= '$inicio'" 2>/dev/null || echo 0)
  [ "${evento:-0}" -ge 1 ] && ok "webhook recebido e registrado" || falha "webhook do device $dev não chegou ao Palantir"
  rec_evento=$("${psql[@]}" "SELECT count(*) FROM river_job WHERE kind = 'reconcile' AND args->>'trigger' = 'reconcile-evento' AND created_at >= '$inicio'" 2>/dev/null || echo 0)
  [ "${rec_evento:-0}" -ge 1 ] && ok "evento agendou o reconcile (M4.1)" || falha "nenhum reconcile agendado depois do evento"
  if [ "${concluido:-0}" -lt 1 ]; then
    falha "provision_device não concluiu em 90 s: $(echo "$linhas" | tr '\n' ' ')"
  elif [ -z "$linhas" ]; then
    ok "provision_device concluído: nada a mudar (device já provisionado, R3)"
  elif echo "$linhas" | grep -q ':error$'; then
    falha "provisionamento com erro: $(echo "$linhas" | tr '\n' ' ')"
  elif echo "$linhas" | grep -qv ':skipped$'; then
    # apply (só contra os fakes): o librenms_id do fake vai para o NetBox.
    lid=$("${nbshell[@]}" -c "from dcim.models import Device; print('LIBRENMS-ID=%s' % Device.objects.get(pk=$dev).custom_field_data.get('librenms_id'))" 2>&1 | sed -n 's/^LIBRENMS-ID=//p')
    [[ "$lid" =~ ^[0-9]+$ ]] && ok "provisionado nos fakes (apply): $(echo "$linhas" | tr '\n' ' ')librenms_id $lid" \
      || falha "apply sem librenms_id no NetBox: $(echo "$linhas" | tr '\n' ' ')"
  else
    ok "provisionamento em dry-run, nada gravado (R2): $(echo "$linhas" | tr '\n' ' ')"
  fi
else
  falha "device de teste do provisionamento não foi criado: $dev"
fi

# Inventário de provisionamento (M4.11): o provision_device e o reconcile
# gravam o estado de cada device em device_inventory; a página
# Provisionamento mostra-o a todos e o "Tentar agora" (approver, CSRF)
# enfileira um provision_device, que segue modes.provision (R2).
if [[ "$dev" =~ ^[0-9]+$ ]]; then
  estado=$("${psql[@]}" "SELECT state FROM device_inventory WHERE netbox_id = $dev" 2>/dev/null || true)
  [ -n "$estado" ] && ok "device $dev no inventário de provisionamento: $estado" || falha "device $dev fora de device_inventory"
  [ "$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Forwarded-User: noc' http://127.0.0.1:8080/provisionamento)" = 200 ] \
    && ok "página Provisionamento visível ao viewer" || falha "página Provisionamento para o viewer"
  prov=$(curl -s -H 'X-Forwarded-User: noc-chefe' http://127.0.0.1:8080/provisionamento)
  pcsrf=$(echo "$prov" | sed -n 's/.*"X-CSRF-Token": "\([0-9a-f]*\)".*/\1/p' | head -1)
  [ "$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Forwarded-User: noc' -X POST -H 'Content-Type: application/json' "http://127.0.0.1:8080/api/v1/provisioning/$dev/retry")" = 403 ] \
    && ok "Tentar agora recusado ao viewer" || falha "viewer pediu provisionamento"
  [ "$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Forwarded-User: noc-chefe' -X POST "http://127.0.0.1:8080/provisionamento/$dev/tentar")" = 403 ] \
    && ok "Tentar agora sem token CSRF recusado (403)" || falha "Tentar agora sem CSRF não deu 403"
  tent_ini=$("${psql[@]}" "SELECT now()")
  tent=$(curl -s -H 'X-Forwarded-User: noc-chefe' -H "X-CSRF-Token: $pcsrf" -X POST "http://127.0.0.1:8080/provisionamento/$dev/tentar")
  na_fila=$("${psql[@]}" "SELECT count(*) FROM river_job WHERE kind = 'provision_device' AND (args->>'netbox_id')::int = $dev AND (created_at >= '$tent_ini' OR state IN ('available','scheduled','running','retryable','pending'))" 2>/dev/null || echo 0)
  echo "$tent" | grep -Eq "pedido|já há um provisionamento" && [ "${na_fila:-0}" -ge 1 ] \
    && ok "Tentar agora pelo portal: $tent" || falha "Tentar agora: '$tent' (jobs: $na_fila)"
fi

# Portal (M4.2): o usuário vem em X-Forwarded-User (como do Caddy); sem
# ele, 401. Viewer consulta; gerência e reconcile só para approver.
portal() { curl -s -o /dev/null -w '%{http_code}' "$@"; }
[ "$(portal http://127.0.0.1:8080/)" = 401 ] && ok "portal sem usuário: 401" || falha "portal sem usuário não deu 401"
inicio=$(curl -s -H 'X-Forwarded-User: noc' http://127.0.0.1:8080/)
echo "$inicio" | grep -q "<span>noc</span><span class=\"papel\">viewer</span>" && ok "portal como viewer" || falha "portal como viewer: $(echo "$inicio" | head -c 300)"
[ "$(portal -H 'X-Forwarded-User: noc' http://127.0.0.1:8080/gerencia)" = 403 ] && ok "gerência recusada ao viewer" || falha "viewer abriu a gerência"
[ "$(portal -H 'X-Forwarded-User: noc' -X POST -H 'Content-Type: application/json' http://127.0.0.1:8080/api/v1/run/reconcile)" = 403 ] \
  && ok "reconcile recusado ao viewer" || falha "viewer disparou o reconcile"
ger=$(curl -s -H 'X-Forwarded-User: noc-chefe' http://127.0.0.1:8080/gerencia)
echo "$ger" | grep -q "Testar conexão" && echo "$ger" | grep -q "netbox_token" && ! echo "$ger" | grep -q "nbt_" \
  && ok "gerência do approver, sem valores de credencial" || falha "gerência do approver: $(echo "$ger" | head -c 300)"
run=$(curl -s -H 'X-Forwarded-User: noc-chefe' -X POST -H 'Content-Type: application/json' http://127.0.0.1:8080/api/v1/run/reconcile)
echo "$run" | grep -Eq "enfileirado|já há um reconcile" && ok "reconcile pelo portal: $run" || falha "reconcile pelo portal: $run"
status=$(curl -s -H 'X-Forwarded-User: noc' http://127.0.0.1:8080/api/v1/status)
echo "$status" | grep -q '"kind":"reconcile"' && ok "/api/v1/status com o job reconcile" || falha "/api/v1/status: $(echo "$status" | head -c 300)"

# Sincronizar (M4.9): o approver pede pelo portal; o ciclo roda com o
# gatilho sincronizar e o resumo da execução traz a varredura (o que falta
# no LibreNMS ou no Netdisco vai para o provision_device, que segue
# modes.provision). Viewer não sincroniza.
[ "$(portal -H 'X-Forwarded-User: noc' -X POST -H 'Content-Type: application/json' http://127.0.0.1:8080/api/v1/run/sync)" = 403 ] \
  && ok "sincronizar recusado ao viewer" || falha "viewer disparou a sincronização"
sync_ini=$("${psql[@]}" "SELECT now()" 2>/dev/null)
sync=$(curl -s -H 'X-Forwarded-User: noc-chefe' -X POST -H 'Content-Type: application/json' http://127.0.0.1:8080/api/v1/run/sync)
echo "$sync" | grep -Eq "enfileirada|já há uma sincronização" && ok "sincronizar pelo portal: $sync" || falha "sincronizar pelo portal: $sync"
sync_res=""
for _ in $(seq 1 60); do
  sync_res=$("${psql[@]}" "SELECT summary->'sincronizacao' FROM import_runs WHERE trigger = 'sincronizar' AND started_at >= '$sync_ini' ORDER BY id DESC LIMIT 1" 2>/dev/null || true)
  [ -n "$sync_res" ] && break
  sleep 3
done
echo "$sync_res" | grep -q '"enfileirados"' && ok "sincronização concluída: $sync_res" || falha "sincronização sem resumo em 180 s: '$sync_res'"

# Decisões (M4.3): exceção e reabertura de uma pendência; aprovar e
# tentar de novo só valem para os tipos certos; o formulário lê sites e
# roles do NetBox local. A aprovação que cria device é coberta pelos
# testes (o cenário dos fakes não tem device sem site). Desde a 0.5.4 a
# importação dos fakes não deixa pendência aberta: sem nenhuma, o roteiro
# cria uma de teste no banco do Palantir, com um kind fora de import_ (o
# reconcile na fila não a fecha). A pendência usada não pode ser de um
# tipo que se aprova (sem site, sem role, device descoberto).
pid=$(runs_db "SELECT id FROM pending_items WHERE status = 'open'
  AND kind NOT IN ('import_sem_site', 'import_sem_role', 'import_device_descoberto') ORDER BY id LIMIT 1")
if ! [[ "$pid" =~ ^[0-9]+$ ]]; then
  runs_db "UPDATE pending_items SET status = 'open', decided_by = NULL, decided_at = NULL
    WHERE kind = 'teste_smoke' AND status NOT IN ('resolved', 'applied')" >/dev/null
  pid=$(runs_db "SELECT id FROM pending_items WHERE kind = 'teste_smoke' AND status = 'open' LIMIT 1")
  [[ "$pid" =~ ^[0-9]+$ ]] || pid=$(runs_db "INSERT INTO pending_items (kind, object_key, source) VALUES ('teste_smoke', 'SMOKE-01', 'smoke') RETURNING id" | head -1)
fi
if [[ "$pid" =~ ^[0-9]+$ ]]; then
  api() { curl -s -o /dev/null -w '%{http_code}' -H 'X-Forwarded-User: noc-chefe' -X POST -H 'Content-Type: application/json' "http://127.0.0.1:8080/api/v1/pending/$pid/$1"; }
  [ "$(api exception)" = 200 ] && [ "$(runs_db "SELECT status || ':' || decided_by FROM pending_items WHERE id = $pid")" = "exception:noc-chefe" ] \
    && ok "pendência #$pid marcada como exceção por noc-chefe" || falha "exceção da pendência #$pid"
  [ "$(api exception)" = 409 ] && ok "exceção repetida recusada (409)" || falha "exceção repetida não deu 409"
  [ "$(api reopen)" = 200 ] && [ "$(runs_db "SELECT status FROM pending_items WHERE id = $pid")" = open ] \
    && ok "pendência #$pid reaberta" || falha "reabrir a pendência #$pid"
  [ "$(api approve)" = 409 ] && ok "aprovar recusado para $(runs_db "SELECT kind FROM pending_items WHERE id = $pid")" || falha "aprovar não deu 409"
  [ "$(api retry)" = 409 ] && ok "tentar de novo recusado fora do provisionamento" || falha "tentar de novo não deu 409"
  [ "$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Forwarded-User: noc' -X POST -H 'Content-Type: application/json' "http://127.0.0.1:8080/api/v1/pending/$pid/exception")" = 403 ] \
    && ok "viewer não decide (403)" || falha "viewer decidiu uma pendência"
  form=$(curl -s -H 'X-Forwarded-User: noc-chefe' "http://127.0.0.1:8080/pendencias/$pid/aprovar")
  echo "$form" | grep -q 'value="pop-centro"' && ok "formulário de aprovação com os sites do NetBox" || falha "formulário de aprovação: $(echo "$form" | head -c 200)"
else
  falha "nenhuma pendência aberta para testar as decisões"
fi

# Cadastro pelo portal (M4.8, M4.16, ADR 0010): o viewer vê a lista, só o
# approver com o token CSRF cadastra, com as credenciais do próprio device.
# O ambiente local roda modes.approve_pending em dry-run: a resposta diz o
# que seria criado e nada vai para o banco nem para o NetBox (R2). A
# comunidade é um valor de teste, nunca a de um equipamento (R10).
[ "$(portal -H 'X-Forwarded-User: noc' http://127.0.0.1:8080/cadastro)" = 200 ] && ok "cadastro de devices visível ao viewer" || falha "cadastro de devices para o viewer"
cad=$(curl -s -H 'X-Forwarded-User: noc-chefe' http://127.0.0.1:8080/cadastro)
csrf=$(echo "$cad" | sed -n 's/.*"X-CSRF-Token": "\([0-9a-f]*\)".*/\1/p' | head -1)
role=$(echo "$cad" | tr '\n' ' ' | sed -n 's/.*name="role"><option value="">[^<]*<\/option><option value="\([^"]*\)".*/\1/p')
platform=$(echo "$cad" | tr '\n' ' ' | sed -n 's/.*name="platform" required><option value="">platform…<\/option><option>\([^<]*\)<\/option>.*/\1/p')
echo "$cad" | grep -q 'name="snmp_comunidade"' && ! echo "$cad" | grep -q 'name="perfil"' \
  && ok "formulário do cadastro com credenciais do device, sem perfil" || falha "formulário do cadastro sem os blocos de credencial"
cadastra() { curl -s -w '\n%{http_code}' -H 'X-Forwarded-User: noc-chefe' "$@" http://127.0.0.1:8080/cadastro \
  --data-urlencode ip=192.0.2.200 --data-urlencode site=pop-centro --data-urlencode "role=$role" \
  --data-urlencode "platform=${platform:-nenhuma}" --data-urlencode monitorar=1 \
  --data-urlencode snmp=1 --data-urlencode snmp_opcao=v2c --data-urlencode snmp_comunidade=comunidade-de-teste; }
# Platform é obrigatória (R7, M4.11): sem ela, 400 antes de qualquer ciclo.
sem_platform=$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Forwarded-User: noc-chefe' -H "X-CSRF-Token: $csrf" http://127.0.0.1:8080/cadastro \
  --data-urlencode ip=192.0.2.201 --data-urlencode monitorar=1 --data-urlencode snmp=1 --data-urlencode snmp_comunidade=comunidade-de-teste)
[ "$sem_platform" = 400 ] && ok "cadastro sem platform recusado (400, R7)" || falha "cadastro sem platform: HTTP $sem_platform"
# Com Monitorar, a credencial SNMP do device é obrigatória (R7).
sem_snmp=$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Forwarded-User: noc-chefe' -H "X-CSRF-Token: $csrf" http://127.0.0.1:8080/cadastro \
  --data-urlencode ip=192.0.2.202 --data-urlencode "platform=${platform:-nenhuma}" --data-urlencode monitorar=1)
[ "$sem_snmp" = 400 ] && ok "cadastro monitorado sem SNMP recusado (400, R7)" || falha "cadastro sem SNMP: HTTP $sem_snmp"
[ "$(cadastra | tail -1)" = 403 ] && ok "cadastro sem token CSRF recusado (403)" || falha "cadastro sem token CSRF não deu 403"
antes=$(runs_db "SELECT count(*) FROM portal_devices")
creds_antes=$(runs_db "SELECT count(*) FROM device_credentials")
resp=$(cadastra -H "X-CSRF-Token: $csrf")
echo "$resp" | grep -q "dry-run" && [ "$(runs_db "SELECT count(*) FROM portal_devices")" = "$antes" ] \
  && [ "$(runs_db "SELECT count(*) FROM device_credentials")" = "$creds_antes" ] \
  && [ "$("${nbshell[@]}" -c "from ipam.models import IPAddress; print('IPS=%d' % IPAddress.objects.filter(address__net_host='192.0.2.200').count())" 2>&1 | sed -n 's/^IPS=//p')" = 0 ] \
  && ok "cadastro pelo portal em dry-run, nada gravado (R2): $(echo "$resp" | head -1 | head -c 160)" || falha "cadastro em dry-run: $(echo "$resp" | head -c 300)"
echo "$resp" | grep -q "comunidade-de-teste" && falha "a comunidade voltou na resposta (R10)" || ok "a comunidade não volta na resposta (R10)"
"${compose[@]}" logs palantir 2>&1 | grep -q "comunidade-de-teste" && falha "a comunidade foi para o log (R10)" || ok "a comunidade não vai ao log (R10)"

# Exclusão em cascata (M4.16, R4): pede o nome do device; em dry-run nada
# sai do cadastro nem do NetBox.
alvo=$(runs_db "SELECT id || '|' || COALESCE(name, '') FROM portal_devices WHERE deleted_at IS NULL AND netbox_id IS NOT NULL ORDER BY id LIMIT 1")
if [ -n "$alvo" ] && [ -n "${alvo#*|}" ]; then
  aid=${alvo%%|*}; anome=${alvo#*|}
  errado=$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Forwarded-User: noc-chefe' -H "X-CSRF-Token: $csrf" "http://127.0.0.1:8080/cadastro/$aid/excluir" --data-urlencode confirmar=outro-nome)
  [ "$errado" = 400 ] && ok "excluir com o nome errado recusado (400)" || falha "excluir com o nome errado: HTTP $errado"
  exc=$(curl -s -H 'X-Forwarded-User: noc-chefe' -H "X-CSRF-Token: $csrf" "http://127.0.0.1:8080/cadastro/$aid/excluir" --data-urlencode "confirmar=$anome")
  echo "$exc" | grep -q "dry-run" && [ "$(runs_db "SELECT count(*) FROM portal_devices WHERE id = $aid AND deleted_at IS NULL")" = 1 ] \
    && ok "excluir $anome em dry-run, nada apagado (R2, R4)" || falha "excluir em dry-run: $(echo "$exc" | head -c 300)"
else
  falha "nenhum device do cadastro ligado ao NetBox para testar a exclusão ('$alvo')"
fi

# Gerência sem a tela de perfis (ADR 0010).
[ "$(portal -H 'X-Forwarded-User: noc-chefe' http://127.0.0.1:8080/gerencia/perfil)" = 404 ] && ok "tela de perfis removida" || falha "a gerência ainda tem a tela de perfis"

# Matriz de sincronização (M4.17, R0): todo device do seed está no cadastro
# (adotado do NetBox) e aparece na matriz.
[ "$(portal -H 'X-Forwarded-User: noc' http://127.0.0.1:8080/sincronizacao)" = 200 ] && ok "matriz de sincronização visível ao viewer" || falha "página de sincronização"
matriz=$(curl -s -H 'X-Forwarded-User: noc' http://127.0.0.1:8080/api/v1/sync-matrix)
total=$(echo "$matriz" | python3 -c 'import json,sys; print(json.load(sys.stdin)["total"])' 2>/dev/null || true)
[ "$total" = "$(runs_db "SELECT count(*) FROM portal_devices WHERE deleted_at IS NULL")" ] && [ "${total:-0}" -gt 0 ] \
  && ok "matriz com os $total devices do cadastro: $(echo "$matriz" | python3 -c 'import json,sys; d=json.load(sys.stdin); print("%d iguais nos quatro sistemas, %d fora do cadastro" % (d["synced"], d["outside_registry"]))')" \
  || falha "matriz de sincronização: $(echo "$matriz" | head -c 300)"

# Mapa físico (M4.4): a foto do último ciclo completo tem o POP do seed,
# com o cabo RB-CENTRO-01 ↔ SW-CENTRO-01 do NetBox local; nenhum fake vê
# esse enlace, então o estado é "sem-enlace".
mapa=$(curl -s -H 'X-Forwarded-User: noc' "http://127.0.0.1:8080/api/v1/map?site=POP-CENTRO")
echo "$mapa" | grep -q '"source":"RB-CENTRO-01"' && echo "$mapa" | grep -q '"state":"sem-enlace"' \
  && ok "mapa do POP-CENTRO com o cabo do seed (sem enlace observado)" || falha "mapa: $(echo "$mapa" | head -c 300)"
[ "$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Forwarded-User: noc' http://127.0.0.1:8080/mapa)" = 200 ] \
  && [ "$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Forwarded-User: noc' http://127.0.0.1:8080/static/cytoscape-3.35.0.min.js)" = 200 ] \
  && ok "página do mapa e Cytoscape.js embutido" || falha "página do mapa ou Cytoscape.js"
for f in mapa.js tema.js palantir.css fonts/poppins-latin-400-normal.woff2; do
  [ "$(curl -s -o /dev/null -w '%{http_code}' -H 'X-Forwarded-User: noc' "http://127.0.0.1:8080/static/$f")" = 200 ] \
    && ok "portal serve /static/$f" || falha "portal não serve /static/$f"
done

# VLANs e exportação (M6.3): páginas e API dos caminhos gravados pelo ciclo,
# mapa de todos os POPs e arquivos DOT e draw.io (pelo portal e pela CLI).
vid=$(runs_db "SELECT vlan_id FROM vlan_paths ORDER BY vlan_id LIMIT 1")
viewer() { curl -s -H 'X-Forwarded-User: noc' "$@"; }
if [[ "$vid" =~ ^[0-9]+$ ]]; then
  [ "$(portal -H 'X-Forwarded-User: noc' http://127.0.0.1:8080/vlans)" = 200 ] \
    && viewer "http://127.0.0.1:8080/vlans/$vid" | grep -q "VLAN $vid" \
    && viewer "http://127.0.0.1:8080/api/v1/vlans/global/$vid/path" | grep -q "\"vlan\":$vid" \
    && ok "páginas e API da VLAN $vid" || falha "páginas ou API da VLAN $vid"
  dot=$(viewer "http://127.0.0.1:8080/export/vlan/$vid.dot")
  echo "$dot" | head -1 | grep -q '^digraph ' && ok "caminho da VLAN $vid em DOT" || falha "export DOT da VLAN: $(echo "$dot" | head -c 200)"
  viewer "http://127.0.0.1:8080/export/topologia.drawio?site=*" | python3 -c 'import sys, xml.dom.minidom; xml.dom.minidom.parseString(sys.stdin.buffer.read())' \
    && ok "topologia de todos os POPs em draw.io (XML bem formado)" || falha "export draw.io da topologia"
  cli=$("${compose[@]}" exec -T palantir palantir export --format dot --site '*' --config /etc/inet-palantir/config.yaml --secrets /etc/inet-palantir/secrets.yaml 2>&1)
  [ "$cli" = "$(viewer "http://127.0.0.1:8080/export/topologia.dot?site=*")" ] \
    && ok "palantir export dá o mesmo DOT do portal" || falha "palantir export: $(echo "$cli" | head -c 200)"
else
  falha "sem VLAN gravada para conferir as páginas de VLAN (consulta: '$vid')"
fi

# Conexões (M4.7): com as permissões do seed, o Palantir lê wireless links
# e cable bundles sem aviso de falta de acesso.
if "${compose[@]}" logs palantir 2>&1 | grep -q "sem acesso aos wireless links\|sem acesso aos cable bundles"; then
  falha "o usuário palantir não lê wireless links ou cable bundles (permissões do seed)"
else
  ok "wireless links e cable bundles lidos (permissões do seed)"
fi

# Resumo diário (M4.5): o palantir summary lê o banco e, com --send e
# telegram.mode: log, só registra a mensagem no log.
resumo=$("${compose[@]}" exec -T palantir palantir summary --send --config /etc/inet-palantir/config.yaml --secrets /etc/inet-palantir/secrets.yaml 2>&1)
echo "$resumo" | grep -q "Pendências: " && echo "$resumo" | grep -q "Ciclos:" && echo "$resumo" | grep -q "só registrado no log" \
  && ok "resumo diário: $(echo "$resumo" | sed -n 's/^Pendências: //p')" || falha "resumo diário: $(echo "$resumo" | head -c 300)"
echo "$resumo" | grep -Eq "nbt_|Bearer|bot[0-9]+:" && falha "resumo com segredo (R10)" || ok "resumo sem segredo (R10)"

if (( falhas > 0 )); then
  echo "$falhas verificação(ões) falharam"
  exit 1
fi
echo "ambiente local ok"
