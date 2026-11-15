Saudações. Nesse tutorial vou ensinar como subir **um único provedor OpenAI** com **10 contas diferentes**, da conta perfeita e ilimitada até a conta apertada e cheia de problemas, tudo em poucos minutos e com HTTPS pelo **Traefik**.

É a versão enxuta do [tutorial-01](tutorial-01.md): lá são seis provedores abertos para quebrar o roteador na força bruta. Aqui é um provedor só, e o foco é testar **como o roteador trata contas de qualidades diferentes**: failover entre chaves, retry, backoff de 429, circuito aberto e balanceamento.

Pré-requisitos (constam em outros artigos aqui do blog e no tutorial-01):

- **Docker** e **Docker Compose v2**;
- **Traefik v3** em contêiner, com a rede externa `network_public`, os entrypoints `web` e `websecure` e o certresolver `letsencrypt`;
- **Um registro DNS** `wwz-openai.example.com` apontando para o servidor (troque `example.com` pelo seu domínio em todo o tutorial);
- O **roteador** que você quer testar.

## 1 – As 10 contas

Cada conta é uma **chave de API** própria, com limites e taxa de falha crescentes. A conta 1 é a perfeita; a conta 10 é a que todo mundo odeia.

- **wwz-conta-01**: sem limite nenhum, **0% de erro**, latência zero;
- **wwz-conta-02**: 600 000 req/min, 20 000 conexões simultâneas, **2% de erro**;
- **wwz-conta-03**: 120 000 req/min, 10 000 conexões, **4% de erro**;
- **wwz-conta-04**: 60 000 req/min, 5 000 conexões, **6% de erro**;
- **wwz-conta-05**: 30 000 req/min, 2 000 conexões, **8% de erro**, começa a cortar stream no meio;
- **wwz-conta-06**: 12 000 req/min, 1 000 conexões, **10% de erro**;
- **wwz-conta-07**: 6 000 req/min, 500 conexões, **12% de erro**;
- **wwz-conta-08**: 3 000 req/min, 200 conexões, **15% de erro**;
- **wwz-conta-09**: 1 200 req/min, 100 conexões, **18% de erro**;
- **wwz-conta-10**: **300 req/min**, **20 conexões**, 40 000 tokens/min e **20% de erro**, com reset de conexão e stream truncado.

Dois mecanismos diferentes trabalham ao mesmo tempo, e vale entender a diferença:

- **Limites** (`rpm`, `tpm`, `concurrency`): passou do teto, o WWZ devolve **429** com os headers `x-ratelimit-*` e `retry-after`, igual a OpenAI. É erro **determinístico**: depende da sua taxa;
- **Taxa de falha** (`errors`): sorteio por requisição, **independente da taxa**. Sai 429, 500, 502, 503, 504, reset de conexão e stream cortado, tudo no formato exato da OpenAI.

Ou seja, a conta 10 acumula os dois: mesmo devagarinho ela falha 20%, e se você apertar passa dos 300 req/min e leva 429 de verdade.

## 2 – Preparando o servidor

Para criar o diretório de trabalho, execute:

```Bash
# diretorio unico do projeto
mkdir -p /opt/wwz-conta && cd /opt/wwz-conta;
```

Para construir as duas imagens (o simulador e o cliente de carga), execute:

```Bash
# clona o repositorio e constroi as imagens
git clone https://github.com/patrickbrandao/white-wizard /opt/white-wizard-src;
cd /opt/white-wizard-src;
docker build -t white-wizard:stress .;
docker build --target wwz-load -t white-wizard-load:stress .;
cd /opt/wwz-conta;
```

Se você já fez o tutorial-01, as imagens `white-wizard:stress` e `white-wizard-load:stress` já existem. Pule esse passo.

## 3 – A configuração

Para criar o YAML com as 10 contas, execute:

```Bash
# 10 contas, 10 chaves, 10 perfis de erro
cat > wwz.yaml <<'EOF'
server:
  listen: ":8000"
  auth: keys
  reuseport: true
  concurrency: 1000000
  trusted_proxies: [10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16]

admin:
  listen: ":9000"

drivers:
  - {name: openai}

# dez contas: da 01 (perfeita e ilimitada) a 10 (limites apertados e 20% de falhas)
accounts:
  - {id: conta-01}
  - {id: conta-02, limits: {rpm: 600000, tpm: 100000000, concurrency: 20000}}
  - {id: conta-03, limits: {rpm: 120000, tpm: 20000000, concurrency: 10000}}
  - {id: conta-04, limits: {rpm: 60000, tpm: 10000000, concurrency: 5000}}
  - {id: conta-05, limits: {rpm: 30000, tpm: 5000000, concurrency: 2000}}
  - {id: conta-06, limits: {rpm: 12000, tpm: 2000000, concurrency: 1000}}
  - {id: conta-07, limits: {rpm: 6000, tpm: 1000000, concurrency: 500}}
  - {id: conta-08, limits: {rpm: 3000, tpm: 500000, concurrency: 200}}
  - {id: conta-09, limits: {rpm: 1200, tpm: 200000, concurrency: 100}}
  - {id: conta-10, limits: {rpm: 300, tpm: 40000, concurrency: 20}}

keys:
  - {key: wwz-conta-01, label: conta-01, account: conta-01, errors: sem-erro, latency: fast}
  - {key: wwz-conta-02, label: conta-02, account: conta-02, errors: erro-02, latency: gpt-4o-like}
  - {key: wwz-conta-03, label: conta-03, account: conta-03, errors: erro-04, latency: gpt-4o-like}
  - {key: wwz-conta-04, label: conta-04, account: conta-04, errors: erro-06, latency: gpt-4o-like}
  - {key: wwz-conta-05, label: conta-05, account: conta-05, errors: erro-08, latency: gpt-4o-like}
  - {key: wwz-conta-06, label: conta-06, account: conta-06, errors: erro-10, latency: gpt-4o-like}
  - {key: wwz-conta-07, label: conta-07, account: conta-07, errors: erro-12, latency: gpt-4o-like}
  - {key: wwz-conta-08, label: conta-08, account: conta-08, errors: erro-15, latency: gpt-4o-like}
  - {key: wwz-conta-09, label: conta-09, account: conta-09, errors: erro-18, latency: gpt-4o-like}
  - {key: wwz-conta-10, label: conta-10, account: conta-10, errors: erro-20, latency: gpt-4o-like}

profiles:
  errors:
    sem-erro: {rate: 0}
    erro-02: {rate: 2, types: [rate_limit, server_error]}
    erro-04: {rate: 4, types: [rate_limit, server_error]}
    erro-06: {rate: 6, types: [rate_limit, server_error, overloaded]}
    erro-08: {rate: 8, types: [rate_limit, server_error, overloaded], mid_stream_rate: 1}
    erro-10: {rate: 10, types: [rate_limit, server_error, overloaded, bad_gateway], mid_stream_rate: 2}
    erro-12: {rate: 12, types: [rate_limit, server_error, overloaded, bad_gateway], mid_stream_rate: 3}
    erro-15: {rate: 15, types: [rate_limit, server_error, overloaded, bad_gateway, gateway_timeout], mid_stream_rate: 4}
    erro-18: {rate: 18, types: [rate_limit, server_error, overloaded, bad_gateway, gateway_timeout], mid_stream_rate: 5}
    erro-20: {rate: 20, types: [rate_limit, server_error, overloaded, bad_gateway, gateway_timeout, connection_reset], mid_stream_rate: 6, mid_stream_types: [stream_truncated, stream_error_event]}

models:
  - id: wwz-fast
    owned_by: white-wizard
    protocols: [openai]
    context_window: 128000
    capabilities: {tools: true, reasoning: true, json_schema: true}
    generation: default
EOF
```

O que importa nesse arquivo:

- **auth: keys**: agora a chave importa. Chave desconhecida recebe 401, como na OpenAI. Isso serve para testar o roteador com credencial errada;
- **accounts**: onde ficam os limites. Os limites contam **na conta**, não na chave, como nos provedores de verdade;
- **keys**: liga cada chave à sua conta, ao seu perfil de erros e ao seu perfil de latência. A conta 1 usa latência `fast` (zero), as demais usam `gpt-4o-like` (TTFT de uns 350 ms);
- **profiles.errors**: os dez perfis de falha. Os tipos de erro aumentam junto com a taxa, e a partir da conta 5 aparece falha no meio do stream (`mid_stream_rate`). A partir da conta 8 entra o `gateway_timeout`: o 504 só sai depois do `timeout_delay`, que por padrão é 30 s, como num gateway de verdade, então essas requisições ficam 30 s em voo (cabe no `--timeout 120s` do `wwz-load`). Para um 504 rápido, acrescente `timeout_delay: 1s` ao perfil (specs 003 e 009);
- **A conta 1 não declara `limits`**: sem limite é sem limite. Os headers `x-ratelimit-*` dela mostram um teto informativo, mas nada é bloqueado.

Para validar a configuração, execute:

```Bash
# wwz validate usa o mesmo parser do servidor (campo desconhecido e erro)
docker run --rm -v /opt/wwz-conta:/c:ro white-wizard:stress validate -config /c/wwz.yaml | tail -1;
    # valid: config ok; 6 scenarios, 0 failed, 0 warnings
```

## 4 – O compose

Para criar o compose, com o token admin aleatório e o Traefik cuidando do HTTPS, execute:

```Bash
# variaveis do compose
cat > .env <<EOF
WWZ_ADMIN_TOKEN=$(openssl rand -hex 24)
DOMINIO=example.com
EOF
chmod 600 .env;

# um servico so: o provedor openai com as 10 contas
cat > docker-compose.yml <<'EOF'
name: wwz-conta

services:
  wwz-openai:
    image: white-wizard:stress
    container_name: wwz-openai
    restart: unless-stopped
    read_only: true
    tmpfs: [/run, /tmp]
    security_opt: ["no-new-privileges:true"]
    cap_drop: [ALL]
    cpus: 4
    mem_limit: 8g
    ulimits:
      nofile: {soft: 1048576, hard: 1048576}
    environment:
      WWZ_ADMIN_TOKEN: ${WWZ_ADMIN_TOKEN}
      WWZ_CONFIG: /etc/wwz/wwz.yaml
      WWZ_LOG_LEVEL: warn
    volumes: ["./wwz.yaml:/etc/wwz/wwz.yaml:ro"]
    networks: [interna, network_public]
    labels:
      traefik.enable: "true"
      traefik.docker.network: network_public
      traefik.http.routers.wwz-openai.entrypoints: web,websecure
      traefik.http.routers.wwz-openai.rule: Host(`wwz-openai.${DOMINIO}`)
      traefik.http.routers.wwz-openai.tls: "true"
      traefik.http.routers.wwz-openai.tls.certresolver: letsencrypt
      traefik.http.services.wwz-openai.loadbalancer.server.port: "8000"

networks:
  interna:
    name: wwz-conta-interna
  network_public:
    external: true
    name: network_public
EOF
```

Para subir, execute:

```Bash
# sobe e espera o healthcheck
docker compose up -d --wait;
    # Container wwz-openai Healthy
```

## 5 – Testando as contas

Para testar a conta 1 pelo HTTPS, execute:

```Bash
# conta perfeita: 200 sempre
curl -s -o /dev/null -w '%{http_code}\n' https://wwz-openai.example.com/v1/chat/completions -H 'Authorization: Bearer wwz-conta-01' -H 'content-type: application/json' -d '{"model":"wwz-fast","messages":[{"role":"user","content":"oi"}],"max_tokens":20}';
    # 200
```

Para ver a conta 10 sofrendo, execute:

```Bash
# 20 requisicoes seguidas na conta 10: espere uns 4 erros (20%)
for i in $(seq 1 20); do curl -s -o /dev/null -w '%{http_code} ' https://wwz-openai.example.com/v1/chat/completions -H 'Authorization: Bearer wwz-conta-10' -H 'content-type: application/json' -d '{"model":"wwz-fast","messages":[{"role":"user","content":"oi"}],"max_tokens":20}'; done; echo;
    # 200 200 200 503 200 200 200 200 429 200 200 200 200 200 500 200 200 200 200 200
```

_A saída acima é um exemplo; o sorteio muda a cada execução._

Para conferir que uma chave inventada é recusada, execute:

```Bash
# chave desconhecida: 401, como no provedor real
curl -s -o /dev/null -w '%{http_code}\n' https://wwz-openai.example.com/v1/chat/completions -H 'Authorization: Bearer chave-que-nao-existe' -H 'content-type: application/json' -d '{"model":"wwz-fast","messages":[{"role":"user","content":"oi"}]}';
    # 401
```

## 6 – Disparando contra o roteador

O cliente sobe **10 contêineres em paralelo**, um por conta, todos com a **mesma taxa**. Assim, a diferença nos resultados é só a qualidade da conta. Para disparar, execute:

```Bash
# defina o alvo: o proprio wwz (linha de base) ou o seu roteador
ALVO=https://wwz-openai.example.com;
# taxa (req/s) e duracao de cada conta
RPS=100; DURACAO=60s;

# um conteiner wwz-load por conta, todos ao mesmo tempo
for i in 01 02 03 04 05 06 07 08 09 10; do docker run -d --name cli-conta-$i --network host white-wizard-load:stress wwz-load run --target $ALVO --key wwz-conta-$i --rps $RPS --duration $DURACAO --max-inflight 100000 --timeout 120s --progress 0; done;
```

Para apontar para o roteador, troque `ALVO` pela URL dele e as chaves `wwz-conta-NN` pelas chaves que o roteador conhece. O roteador deve ter como upstream o `https://wwz-openai.example.com`, com as 10 chaves cadastradas como 10 contas diferentes.

Para ver o resultado quando terminarem (60 s), execute:

```Bash
# uma linha por conta: requisicoes, ok e erros
for i in 01 02 03 04 05 06 07 08 09 10; do echo -n "conta-$i  "; docker logs cli-conta-$i 2>&1 | grep -E "^  ok " ; done;
    # conta-01    ok 6000  errors 0 (0%)  dropped 0
    # conta-02    ok 5880  errors 120 (2%)  dropped 0
    # ...
    # conta-10    ok ...   errors ... (...%)  dropped 0
```

O esperado a 100 req/s (6 000 req/min) por conta:

- **Contas 1 a 6**: só a taxa de falha sorteada, de 0% a uns 10% de erro (o teto de 12 000 req/min ainda não é atingido);
- **Conta 7**: 6 000 req/min é exatamente o limite dela, então além dos 12% sorteados aparecem alguns 429 de limite;
- **Contas 8, 9 e 10**: a taxa pedida passa do limite. Metade ou mais das requisições recebe **429** de verdade, além dos erros sorteados. A conta 10 deve ficar com a maior parte dos erros.

Para ver o detalhe do tipo de erro de uma conta, execute:

```Bash
# o relatorio completo da conta 10
docker logs cli-conta-10 2>&1 | tail -20;
```

Para limpar os clientes e rodar de novo, execute:

```Bash
# remove os 10 conteineres cliente
docker rm -f $(docker ps -a --filter name=cli-conta- -q);
```

## 7 – Acompanhando por conta

O `wwz-load top` mostra uma linha **por chave**, com requisições e status. Para abri-lo, execute:

```Bash
# painel ao vivo na rede interna do servidor
. /opt/wwz-conta/.env;
docker run --rm -it --network wwz-conta-interna -e WWZ_ADMIN_TOKEN=$WWZ_ADMIN_TOKEN white-wizard-load:stress wwz-load top --admin http://wwz-openai:9000;
    # KEY       STATUS  REQ/S  REQUESTS  SPEND USD
    # conta-01  active  100.0  6000      0.0000
    # conta-02  active  100.0  6000      0.0000
    # ...
```

## 8 – Variações para o teste

Para trocar **o que** cada conta recebe, troque os parâmetros do `wwz-load`:

- **Sem streaming**: acrescente `--stream=false`;
- **Conexões fixas em vez de taxa**: troque `--rps $RPS` por `--concurrency 200`. A conta 10 só aceita 20 simultâneas, e o resto toma 429;
- **Agentes com tool calls**: troque `run` por `agents` e use `--agents 50 --profile mixed --turns 5 --tool-prob 60 --duration 60s`;
- **Subir a taxa até quebrar**: troque `--rps $RPS --duration $DURACAO` por `--ramp 10:2000:10m --step-duration 30s`.

Para mudar o **comportamento das contas**, edite os `limits` e as taxas em `wwz.yaml` e recarregue sem derrubar nada:

```Bash
# SIGHUP recarrega a configuracao no ar
docker kill --signal=HUP wwz-openai;
```

## 9 – Desmontando

Para derrubar tudo, execute:

```Bash
# remove os clientes e o servidor
docker rm -f $(docker ps -a --filter name=cli-conta- -q) 2>/dev/null;
cd /opt/wwz-conta && docker compose down;
```

## Conclusão

Com uma configuração de menos de 60 linhas você tem dez clientes de qualidades diferentes atrás de um único provedor. Recomendo rodar primeiro direto no WWZ (linha de base) e depois com o roteador no meio: um bom roteador deve devolver **menos erro** do que a conta 10 sozinha, porque faz retry e joga a requisição para as contas melhores.

Agora é contigo. Use sua criatividade: cadastre só as contas 8, 9 e 10 e veja o roteador sobreviver, ou derrube a conta 1 e descubra quem assume o fardo.

Terminamos por hoje!

Patrick Brandão, patrickbrandao@gmail.com

[right] “*Não é porque as coisas são difíceis que não ousamos; é porque não ousamos que elas são difíceis.*“
Sêneca
