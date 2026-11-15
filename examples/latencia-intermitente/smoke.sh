#!/usr/bin/env bash
# Smoke do exemplo latencia-intermitente (ADR 0016, ADR 0056, spec 019): 200
# chamadas a ~10/s, com `seed` fixo, medem o tempo total de cada uma; confere a
# cauda pesada (p50 baixo, p99 alto, razão p99/p50 alta) e que toda resposta é
# 200. Não confere período: os picos não têm período fixo.
set -euo pipefail
source "$(dirname "${BASH_SOURCE[0]}")/../_lib.sh"

ex_init latencia-intermitente 3
ex_up

KEY=wwz-key-demo
URL="http://127.0.0.1:$EX_PORT"
TMP="$(mktemp -d "${TMPDIR:-/tmp}/wwz-ex-latencia.XXXXXX")"
trap '_rc=$?; rm -rf "$TMP"; (exit $_rc); ex_down' EXIT

N=200
echo "== $N chamadas a ~10/s; latência lognormal de cauda pesada (seed 20241)"
# Disparo em segundo plano: uma chamada lenta não atrasa as seguintes. Com o
# `seed` do config.yaml, cada corpo ("teste $i") sorteia sempre a mesma latência.
# O teto da cauda no config.yaml (ttft 20 s, itl 2 s por token, 8 tokens) fica
# abaixo do --max-time.
for ((i = 0; i < N; i++)); do
	(
		r="$(curl -sS --max-time 60 -o /dev/null -w '%{time_total} %{http_code}' \
			-H "Authorization: Bearer $KEY" -H 'Content-Type: application/json' \
			-d "{\"model\":\"gpt-4o-mini\",\"max_tokens\":8,\"messages\":[{\"role\":\"user\",\"content\":\"teste $i\"}]}" \
			"$URL/v1/chat/completions" 2>/dev/null)" || r="99 000"
		printf '%s %s\n' "$i" "$r" >"$TMP/r.$i"
	) &
	sleep 0.1
done
wait

cat "$TMP"/r.* | sort -n >"$TMP/all.txt" # índice, tempo total (s), código
total="$(wc -l <"$TMP/all.txt" | tr -d ' ')"
ex_assert_between "$total" "$N" "$N" "chamadas concluídas"

# Só 200: a cauda pesada é latência, não falha (errors: none).
not200="$(awk '$3!=200' "$TMP/all.txt" | wc -l | tr -d ' ')"
ex_assert_between "$not200" 0 0 "respostas diferentes de 200"

# Percentis (em ms) do tempo total. Limites calibrados amostrando o mesmo
# perfil em 20 000 amostras de 200 chamadas: p50 entre 0,23 e 0,82 s, p99 acima
# de 2,9 s e razão p99/p50 acima de 5,2 no pior caso; a folga cobre a rede e o
# container.
read -r p50 p99 pmax <<<"$(awk '{printf "%d\n", $2*1000}' "$TMP/all.txt" | sort -n | awk '{a[NR]=$1} END{printf "%d %d %d", a[int(NR*0.5)+1], a[int(NR*0.99)+1], a[NR]}')"
echo "p50=${p50} ms  p99=${p99} ms  max=${pmax} ms"
ex_assert_between "$p50" 100 1500 "p50 em ms (baixo; esperado ~0,3-0,6 s)"
ex_assert_between "$p99" 2000 60000 "p99 em ms (alto; esperado ~9 s)"
[ "$p50" -ge 1 ] || p50=1
ratio=$((p99 / p50))
ex_assert_between "$ratio" 3 100000 "razão p99/p50 (piso 3; esperado ~15-25)"

echo "OK latencia-intermitente"
