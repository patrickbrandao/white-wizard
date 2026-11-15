# latencia-intermitente

Picos de latência intermitentes por **cauda pesada**: a maioria das chamadas
responde rápido e uma fração pequena demora segundos, sorteada sem período fixo,
como um provedor real com cauda lenta. Serve para testar timeout, hedging,
retentativa e a reação do roteador a um provedor que às vezes "engasga".

## O que demonstra

A [ADR 0056](../../specs/decisions/0056-latencia-intermitente-como-cauda-pesada.md)
e a spec [019](../../specs/019-exemplos-e-producao.md) definem o exemplo como
cauda pesada, com o mesmo perfil da porta 8002 da produção. O perfil de latência
(spec [008](../../specs/008-latencia.md)) sorteia cada etapa de uma lognormal
parametrizada pela mediana e pelo p99:

- `ttft`: mediana 300 ms, p99 8 s (teto `max_value: 20s`);
- `itl`: mediana 15 ms, p99 400 ms por token (teto `max_value: 2s`).

Os tetos só cortam o extremo da cauda (menos de 0,2 % das chamadas), para o smoke
terminar em tempo previsível. Com `errors: none`, toda resposta é 200: o pico é
uma resposta lenta bem-sucedida, não uma falha. Com `server.seed: 20241`, a
mesma chamada (mesmo corpo) sorteia sempre a mesma latência; corpos diferentes
sorteiam latências diferentes.

Pico com período fixo fica fora do MVP (ADR 0056): para uma janela periódica de
degradação, use `errors.burst` (falhas, spec [009](../../specs/009-erros-e-caos.md))
ou um cenário com passos de `latency` (spec [011](../../specs/011-cenarios.md)).

## Como subir

```bash
make image
cd examples/latencia-intermitente
EX_PORT=18103 docker compose up -d --wait
# uma chamada por 0,2 s, mostrando o tempo total: a maioria abaixo de 1 s e,
# de vez em quando, uma de vários segundos, sem padrão fixo
for i in $(seq 1 100); do
  curl -s -o /dev/null -w '%{time_total} %{http_code}\n' -H 'Authorization: Bearer wwz-key-demo' \
    -H 'Content-Type: application/json' \
    -d "{\"model\":\"gpt-4o-mini\",\"max_tokens\":8,\"messages\":[{\"role\":\"user\",\"content\":\"oi $i\"}]}" \
    http://127.0.0.1:18103/v1/chat/completions; sleep 0.2
done
docker compose down -v
```

Chave: `wwz-key-demo`; modelo `gpt-4o-mini`. Para outra cauda, mude `median` e
`p99` de `ttft` e `itl` em `config.yaml`.

## Smoke

`./smoke.sh` (ou `make example NAME=latencia-intermitente`, ~1 min):

- 200 chamadas a ~10/s em segundo plano (uma chamada lenta não atrasa as
  seguintes), todas com resposta 200;
- p50 do tempo total entre 100 ms e 1,5 s (esperado ~0,3-0,6 s);
- p99 acima de 2 s (esperado ~9 s) e razão p99/p50 >= 3 (esperado ~15-25).

Os limites foram calibrados amostrando o mesmo perfil (20 000 amostras de 200
chamadas): no pior caso, p50 de 0,82 s, p99 de 2,9 s e razão 5,2; a folga cobre
a rede e o container. O smoke não confere período, porque não há.
