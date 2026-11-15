Saudações. Nesse tutorial vou ensinar como colocar o **WWZ** (White Wizard) em produção com os seis provedores de LLM, cada um com o seu nome de DNS e HTTPS gerado pelo **Traefik**, e como disparar contêineres clientes de todos os tipos contra a URL do seu **roteador** até ele pedir arrego.

O objetivo desse primeiro tutorial é um só: **estressar o roteador ao extremo**. Por isso os servidores sobem **abertos** (aceitam qualquer chave) e **ilimitados** (sem rps, sem tpm, sem cota, sem bloqueio). O limite vai ser o roteador, não o simulador.

Pré-requisitos (constam em outros artigos aqui do blog):

- **Docker** e **Docker Compose v2** instalados no servidor dos WWZ e nas máquinas clientes;
- **Traefik v3** rodando em contêiner, com a rede externa `network_public`, os entrypoints `web` e `websecure` e um certresolver chamado `letsencrypt`;
- **Acesso ao DNS** do domínio `example.com` (troque pelo seu em todo o tutorial);
- **Linux** nas máquinas clientes (os clientes usam a rede do host para não estourar o conntrack do Docker);
- O **roteador** que você quer maltratar, com uma URL e uma chave de API para cada provedor.

## 1 – O que vamos montar

O WWZ é um servidor em Go que **finge ser** um provedor de LLM. Ele devolve respostas inventadas no formato exato de cada provedor (texto, raciocínio, tool calls, streaming SSE) e simula latência, erros e quedas. Sem GPU e sem gastar um centavo de API. Pense nele como um time inteiro batendo pênalti ao mesmo tempo no goleiro: o goleiro é o seu roteador.

Vamos subir **seis contêineres**, um por provedor, cada um atrás do Traefik com o seu próprio nome:

```text
   clientes (wwz-load e k6)                       servidor dos WWZ
  +------------------------+                  +----------------------------+
  | 33 cargas em paralelo  |     HTTPS        |  Traefik :443              |
  | openai, anthropic, ... | ---> ROTEADOR -> |   wwz-openai.example.com   |
  +------------------------+     (alvo)       |   wwz-anthropic....        |
                                              |   wwz-openrouter....       |
                                              |   wwz-opencode....         |
                                              |   wwz-gemini....           |
                                              |   wwz-azure....            |
                                              +----------------------------+
```

_Legenda: o roteador fica no meio. O WWZ é o "upstream" dele e os clientes são os "usuários"._

Os nomes, os drivers e as rotas de cada um:

- **https://wwz-openai.example.com**: driver `openai`, rotas `/v1/chat/completions`, `/v1/responses`, `/v1/models`, credencial `Authorization: Bearer`;
- **https://wwz-anthropic.example.com**: driver `anthropic`, rotas `/v1/messages`, `/v1/messages/count_tokens`, credencial `x-api-key` mais `anthropic-version`;
- **https://wwz-openrouter.example.com**: driver `openrouter`, rotas `/api/v1/chat/completions`, `/api/v1/messages`, `/api/v1/responses`, modelo com autor (`white-wizard/wwz-fast`);
- **https://wwz-opencode.example.com**: driver `opencode` (OpenCode Go e Zen), rotas `/zen/go/v1/...`, `/zen/v1/...`, `/inference/...`, exige o header `x-opencode-session`;
- **https://wwz-gemini.example.com**: driver `gemini`, rotas `/v1beta/models/{modelo}:generateContent`, `:streamGenerateContent`, `:countTokens`, credencial `x-goog-api-key`;
- **https://wwz-azure.example.com**: driver `azure`, rotas `/openai/deployments/{modelo}/chat/completions?api-version=...`, `/openai/v1/...`, credencial `api-key`.

## 2 – DNS

Crie **seis registros** apontando para o IP público do servidor onde roda o Traefik. Em formato de zona:

```text
wwz-openai      IN A     203.0.113.10
wwz-anthropic   IN A     203.0.113.10
wwz-openrouter  IN A     203.0.113.10
wwz-opencode    IN A     203.0.113.10
wwz-gemini      IN A     203.0.113.10
wwz-azure       IN A     203.0.113.10
```

Para conferir a propagação, execute:

```Bash
# cada nome deve responder com o ip do servidor
for h in openai anthropic openrouter opencode gemini azure; do dig +short wwz-$h.example.com; done;
    # 203.0.113.10
    # 203.0.113.10
    # 203.0.113.10
    # 203.0.113.10
    # 203.0.113.10
    # 203.0.113.10
```

**CUIDADO**: sem DNS resolvendo, o Let's Encrypt falha o desafio e o Traefik fica emitindo erro no log. Espere propagar antes de subir os contêineres.

## 3 – Preparando o servidor

Para criar o diretório de trabalho, execute:

```Bash
# diretorio unico do projeto
mkdir -p /opt/wwz-stress/conf && cd /opt/wwz-stress;
```

Para criar o arquivo de variáveis (o token admin nasce aleatório), execute:

```Bash
# imagens locais (secao 4), dominio e token do control plane
cat > .env <<EOF
WWZ_IMAGE=white-wizard:stress
WWZ_ADMIN_TOKEN=$(openssl rand -hex 24)
DOMINIO=example.com
WWZ_CPUS=4
WWZ_MEM=8g
EOF
chmod 600 .env;
```

Os dois últimos itens são o teto de cada contêiner (4 CPUs e 8 GiB por provedor, 24 CPUs no total). Num servidor menor, reduza `WWZ_CPUS` e `WWZ_MEM`. Se o simulador saturar antes do roteador, o teste mede o seu servidor e não o roteador. Fica o aviso.

## 4 – As imagens

Para clonar o código e construir as duas imagens (o simulador e o cliente de carga), execute:

```Bash
# clona o repositorio e constroi as imagens
git clone https://github.com/patrickbrandao/white-wizard /opt/white-wizard-src;
cd /opt/white-wizard-src;
docker build -t white-wizard:stress .;
docker build --target wwz-load -t white-wizard-load:stress .;
cd /opt/wwz-stress;
```

Os binários são estáticos e as imagens finais têm poucas dezenas de MB (distroless, usuário não root). A imagem do **simulador** é a `white-wizard`; a do **cliente** é a `white-wizard-load` e traz o `wwz-load`, o `wwz-tools` e o `wwz-drift`.

Se as imagens já estiverem publicadas no Docker Hub, pule o build e puxe:

```Bash
# alternativa: imagens publicadas
docker pull docker.io/tmsoftbrasil/white-wizard:latest;
docker pull docker.io/tmsoftbrasil/white-wizard-load:latest;
docker tag docker.io/tmsoftbrasil/white-wizard:latest white-wizard:stress;
docker tag docker.io/tmsoftbrasil/white-wizard-load:latest white-wizard-load:stress;
```

Para o Gemini e para as rotas que o `wwz-load` não fala, vamos usar o **k6**. Para puxar a imagem, execute:

```Bash
# gerador de carga generico usado nas rotas sem suporte no wwz-load
docker pull grafana/k6:latest;
```

## 5 – Configuração dos servidores: abertos e ilimitados

#### 5.1 – O molde

Os seis servidores usam o mesmo YAML, mudando só o **driver**. Para criar o molde, execute:

```Bash
# molde unico; __DRIVER__ vira o nome do driver em cada servidor
cat > conf/molde.yaml <<'EOF'
server:
  listen: ":8000"
  auth: none
  reuseport: true
  max_rps: 0
  concurrency: 1000000
  max_request_body_mb: 16
  read_timeout: 120s
  idle_timeout: 300s
  trusted_proxies: [10.0.0.0/8, 172.16.0.0/12, 192.168.0.0/16]

admin:
  listen: ":9000"
  debug: false

keys:
  - {key: wwz-key-01, label: exemplo-01}
  - {key: wwz-key-02, label: exemplo-02}
  - {key: wwz-key-03, label: exemplo-03}
  - {key: wwz-key-04, label: exemplo-04}
  - {key: wwz-key-05, label: exemplo-05}

drivers:
  - {name: __DRIVER__}

profiles:
  latency:
    slow:
      ttft: {dist: normal, mean: 8s, stddev: 2s}
      itl: {dist: normal, mean: 80ms, stddev: 20ms}

models:
  - id: wwz-fast
    owned_by: white-wizard
    protocols: ["*"]
    context_window: 128000
    capabilities: {tools: true, reasoning: true, json_schema: true}
    latency: fast
    errors: none
    generation: default
  - id: wwz-realistic
    owned_by: white-wizard
    protocols: ["*"]
    context_window: 128000
    capabilities: {tools: true, reasoning: true, json_schema: true}
    latency: gpt-4o-like
    errors: none
    generation: default
  - id: wwz-flaky
    owned_by: white-wizard
    protocols: ["*"]
    context_window: 32000
    capabilities: {tools: true, reasoning: true}
    latency: slow-flaky
    errors: flaky
    generation: default
  - id: wwz-slow
    owned_by: white-wizard
    protocols: ["*"]
    context_window: 128000
    capabilities: {tools: true, reasoning: true}
    latency: slow
    errors: none
    generation: default
  - id: wwz-outage
    owned_by: white-wizard
    protocols: ["*"]
    context_window: 128000
    capabilities: {tools: true, reasoning: true}
    latency: gpt-4o-like
    errors:
      outages:
        - {schedule: "0 * * * * *", duration: 15s, type: overloaded}
    generation: default
EOF
```

O que importa nesse arquivo:

- **auth: none**: aceita qualquer chave (ou nenhuma). As cinco chaves de `keys` existem como exemplo e aparecem no `top` por nome, mas não são exigidas;
- **max_rps: 0**: sem proteção global de requisições por segundo;
- **concurrency: 1000000**: até um milhão de conexões simultâneas por servidor;
- **reuseport: true**: um listener por CPU, para o kernel distribuir as conexões;
- **trusted_proxies**: confia no `X-Forwarded-*` do Traefik (faixas privadas do Docker), para as URLs absolutas do OpenCode saírem em `https`;
- **keys sem limits**: nenhum rpm, tpm, cota ou gasto. Nada para o WWZ devolver 429 por conta própria;
- **models**: cinco modelos de comportamentos diferentes, descritos na seção 8.

#### 5.2 – Gerando as seis configurações

Para gerar um arquivo por provedor, execute:

```Bash
# um arquivo por driver
for d in openai anthropic openrouter opencode gemini azure; do sed "s/__DRIVER__/$d/" conf/molde.yaml > conf/$d.yaml; done;
```

#### 5.3 – Validando

O próprio simulador confere a configuração antes de subir. Para validar as seis, execute:

```Bash
# wwz validate usa o mesmo parser do servidor (campo desconhecido e erro)
for d in openai anthropic openrouter opencode gemini azure; do docker run --rm -v /opt/wwz-stress/conf:/conf:ro white-wizard:stress validate -config /conf/$d.yaml | tail -1; done;
    # valid: config ok; 6 scenarios, 0 failed, 0 warnings
    # valid: config ok; 6 scenarios, 0 failed, 0 warnings
    # valid: config ok; 6 scenarios, 0 failed, 0 warnings
    # valid: config ok; 6 scenarios, 0 failed, 0 warnings
    # valid: config ok; 6 scenarios, 0 failed, 0 warnings
    # valid: config ok; 6 scenarios, 0 failed, 0 warnings
```

## 6 – O docker-compose do servidor

Cada serviço é um contêiner com um driver, o seu YAML e os labels do Traefik (roteador próprio, TLS e certificado Let's Encrypt). Para criar o compose, execute:

```Bash
# seis servicos, um por provedor, cada um com seu host https
cat > docker-compose.yml <<'EOF'
name: wwz-stress

x-wwz: &wwz
  image: ${WWZ_IMAGE}
  restart: unless-stopped
  read_only: true
  tmpfs: [/run, /tmp]
  security_opt: ["no-new-privileges:true"]
  cap_drop: [ALL]
  environment:
    WWZ_ADMIN_TOKEN: ${WWZ_ADMIN_TOKEN}
    WWZ_CONFIG: /etc/wwz/wwz.yaml
    WWZ_LOG_LEVEL: warn
  ulimits:
    nofile: {soft: 1048576, hard: 1048576}
  cpus: ${WWZ_CPUS:-4}
  mem_limit: ${WWZ_MEM:-8g}
  stop_grace_period: 20s
  networks: [interna, network_public]

services:
  wwz-openai:
    <<: *wwz
    container_name: wwz-openai
    volumes: ["./conf/openai.yaml:/etc/wwz/wwz.yaml:ro"]
    labels:
      traefik.enable: "true"
      traefik.docker.network: network_public
      traefik.http.routers.wwz-openai.entrypoints: web,websecure
      traefik.http.routers.wwz-openai.rule: Host(`wwz-openai.${DOMINIO}`)
      traefik.http.routers.wwz-openai.tls: "true"
      traefik.http.routers.wwz-openai.tls.certresolver: letsencrypt
      traefik.http.services.wwz-openai.loadbalancer.server.port: "8000"

  wwz-anthropic:
    <<: *wwz
    container_name: wwz-anthropic
    volumes: ["./conf/anthropic.yaml:/etc/wwz/wwz.yaml:ro"]
    labels:
      traefik.enable: "true"
      traefik.docker.network: network_public
      traefik.http.routers.wwz-anthropic.entrypoints: web,websecure
      traefik.http.routers.wwz-anthropic.rule: Host(`wwz-anthropic.${DOMINIO}`)
      traefik.http.routers.wwz-anthropic.tls: "true"
      traefik.http.routers.wwz-anthropic.tls.certresolver: letsencrypt
      traefik.http.services.wwz-anthropic.loadbalancer.server.port: "8000"

  wwz-openrouter:
    <<: *wwz
    container_name: wwz-openrouter
    volumes: ["./conf/openrouter.yaml:/etc/wwz/wwz.yaml:ro"]
    labels:
      traefik.enable: "true"
      traefik.docker.network: network_public
      traefik.http.routers.wwz-openrouter.entrypoints: web,websecure
      traefik.http.routers.wwz-openrouter.rule: Host(`wwz-openrouter.${DOMINIO}`)
      traefik.http.routers.wwz-openrouter.tls: "true"
      traefik.http.routers.wwz-openrouter.tls.certresolver: letsencrypt
      traefik.http.services.wwz-openrouter.loadbalancer.server.port: "8000"

  wwz-opencode:
    <<: *wwz
    container_name: wwz-opencode
    volumes: ["./conf/opencode.yaml:/etc/wwz/wwz.yaml:ro"]
    labels:
      traefik.enable: "true"
      traefik.docker.network: network_public
      traefik.http.routers.wwz-opencode.entrypoints: web,websecure
      traefik.http.routers.wwz-opencode.rule: Host(`wwz-opencode.${DOMINIO}`)
      traefik.http.routers.wwz-opencode.tls: "true"
      traefik.http.routers.wwz-opencode.tls.certresolver: letsencrypt
      traefik.http.services.wwz-opencode.loadbalancer.server.port: "8000"

  wwz-gemini:
    <<: *wwz
    container_name: wwz-gemini
    volumes: ["./conf/gemini.yaml:/etc/wwz/wwz.yaml:ro"]
    labels:
      traefik.enable: "true"
      traefik.docker.network: network_public
      traefik.http.routers.wwz-gemini.entrypoints: web,websecure
      traefik.http.routers.wwz-gemini.rule: Host(`wwz-gemini.${DOMINIO}`)
      traefik.http.routers.wwz-gemini.tls: "true"
      traefik.http.routers.wwz-gemini.tls.certresolver: letsencrypt
      traefik.http.services.wwz-gemini.loadbalancer.server.port: "8000"

  wwz-azure:
    <<: *wwz
    container_name: wwz-azure
    volumes: ["./conf/azure.yaml:/etc/wwz/wwz.yaml:ro"]
    labels:
      traefik.enable: "true"
      traefik.docker.network: network_public
      traefik.http.routers.wwz-azure.entrypoints: web,websecure
      traefik.http.routers.wwz-azure.rule: Host(`wwz-azure.${DOMINIO}`)
      traefik.http.routers.wwz-azure.tls: "true"
      traefik.http.routers.wwz-azure.tls.certresolver: letsencrypt
      traefik.http.services.wwz-azure.loadbalancer.server.port: "8000"

networks:
  interna:
    name: wwz-stress-interna
  network_public:
    external: true
    name: network_public
EOF
```

Pontos de atenção:

- **ulimits nofile 1048576**: cada conexão é um descritor de arquivo. Sem isso, o gargalo vira o limite padrão do Docker;
- **read_only, cap_drop ALL, no-new-privileges**: é só um simulador, mas está exposto na internet. Não custa nada endurecer;
- **Sem `ports:`**: quem fala com o mundo é o Traefik, pela rede `network_public`. O control plane (porta 9000) fica só na rede interna, protegido pelo token;
- **container_name fixo**: o nome é o host interno usado pelo `top` (seção 9). Por isso o servidor não escala com `--scale`: é um contêiner por provedor, como combinado.

## 7 – Subindo e testando

Para subir os seis contêineres, execute:

```Bash
# sobe e espera o healthcheck de todos
cd /opt/wwz-stress && docker compose up -d --wait;
    # Container wwz-openai Healthy
    # Container wwz-anthropic Healthy
    # Container wwz-openrouter Healthy
    # Container wwz-opencode Healthy
    # Container wwz-gemini Healthy
    # Container wwz-azure Healthy
```

O certificado sai na primeira requisição HTTPS de cada nome (alguns segundos). Para testar os seis provedores pelo HTTPS, execute (qualquer chave serve, esse é o ponto):

```Bash
# openai
curl -s -o /dev/null -w '%{http_code}\n' https://wwz-openai.example.com/v1/chat/completions -H 'Authorization: Bearer wwz-key-01' -H 'content-type: application/json' -d '{"model":"wwz-fast","messages":[{"role":"user","content":"oi"}],"max_tokens":20}';
    # 200
# anthropic
curl -s -o /dev/null -w '%{http_code}\n' https://wwz-anthropic.example.com/v1/messages -H 'x-api-key: wwz-key-02' -H 'anthropic-version: 2023-06-01' -H 'content-type: application/json' -d '{"model":"wwz-fast","max_tokens":20,"messages":[{"role":"user","content":"oi"}]}';
    # 200
# openrouter (o modelo leva o autor)
curl -s -o /dev/null -w '%{http_code}\n' https://wwz-openrouter.example.com/api/v1/chat/completions -H 'Authorization: Bearer wwz-key-03' -H 'content-type: application/json' -d '{"model":"white-wizard/wwz-fast","messages":[{"role":"user","content":"oi"}],"max_tokens":20}';
    # 200
# opencode go (exige a sessao)
curl -s -o /dev/null -w '%{http_code}\n' https://wwz-opencode.example.com/zen/go/v1/chat/completions -H 'Authorization: Bearer wwz-key-04' -H 'x-opencode-session: ses_1' -H 'content-type: application/json' -d '{"model":"wwz-fast","messages":[{"role":"user","content":"oi"}],"max_tokens":20}';
    # 200
# gemini
curl -s -o /dev/null -w '%{http_code}\n' https://wwz-gemini.example.com/v1beta/models/wwz-fast:generateContent -H 'x-goog-api-key: wwz-key-01' -H 'content-type: application/json' -d '{"contents":[{"role":"user","parts":[{"text":"oi"}]}]}';
    # 200
# azure (o deployment e o id do modelo e api-version e obrigatorio)
curl -s -o /dev/null -w '%{http_code}\n' 'https://wwz-azure.example.com/openai/deployments/wwz-fast/chat/completions?api-version=2024-10-21' -H 'api-key: wwz-key-05' -H 'content-type: application/json' -d '{"messages":[{"role":"user","content":"oi"}],"max_tokens":20}';
    # 200
```

Para ver o streaming SSE de verdade chegando pelo Traefik, execute:

```Bash
# -N desliga o buffer do curl; os chunks devem chegar um a um
curl -sN https://wwz-openai.example.com/v1/chat/completions -H 'Authorization: Bearer qualquer-coisa' -H 'content-type: application/json' -d '{"model":"wwz-realistic","stream":true,"messages":[{"role":"user","content":"conte uma historia"}],"max_tokens":60}' | head -5;
    # data: {"id":"chatcmpl-...","object":"chat.completion.chunk",...}
```

**CRÍTICO**: esses servidores estão **abertos para a internet** e não limitam nada. Quem descobrir os nomes consome CPU e banda do seu servidor. Eles não guardam dado nenhum e não falam com provedor real, então o estrago máximo é CPU. Mesmo assim, derrube-os (seção 15) quando o teste acabar.

## 8 – Os cinco modelos

Todos os servidores expõem os mesmos modelos. A escolha do modelo no cliente escolhe o **comportamento** que o roteador vai ter de engolir:

- **wwz-fast**: sem latência nenhuma, sem erro. É o modelo da vazão máxima: mede só o custo do próprio roteador;
- **wwz-realistic**: latência de modelo grande (TTFT e ITL de uns gpt-4o da vida), sem erro. Segura as conexões abertas de forma realista;
- **wwz-slow**: TTFT de 8 s em média e 80 ms entre tokens. Cada requisição fica uns 10 s a 20 s viva. É o modelo que enche a tabela de conexões do roteador;
- **wwz-flaky**: cerca de 5% de erros variados (429, 500, 503, stream cortado no meio) e latência lenta. Para testar retry e failover;
- **wwz-outage**: devolve **503 overloaded em 15 s de cada minuto** (segundos 0 a 15). Para testar o circuit breaker e a troca de provedor.

E por cima de qualquer modelo, o cliente pode **injetar caos por requisição** com headers `x-wwz-chaos-*` (as cargas `*-caos` da seção 10 fazem isso). Para o caos chegar ao WWZ, o roteador precisa **repassar os headers `x-wwz-*`**. Se não repassar, a carga continua valendo, só sem os erros.

## 9 – Acompanhando o servidor

O `wwz-load top` é um painel de terminal que soma as seis instâncias. Para abri-lo na rede interna do servidor, execute:

```Bash
# painel ao vivo: requisicoes por segundo, erros por tipo, latencias por modelo
. /opt/wwz-stress/.env;
docker run --rm -it --network wwz-stress-interna -e WWZ_ADMIN_TOKEN=$WWZ_ADMIN_TOKEN white-wizard-load:stress wwz-load top --admin http://wwz-openai:9000 --admin http://wwz-anthropic:9000 --admin http://wwz-openrouter:9000 --admin http://wwz-opencode:9000 --admin http://wwz-gemini:9000 --admin http://wwz-azure:9000;
    # wwz-load top  13:49:40  instances 6/6  store memory
    # req/s ...  in_flight ...  streams_open ...  errors/s ...
```

Para ver o consumo de CPU de cada contêiner, execute:

```Bash
# se algum chegar em 400% (4 cpus), o simulador e o gargalo
docker stats --no-stream wwz-openai wwz-anthropic wwz-openrouter wwz-opencode wwz-gemini wwz-azure;
```

## 10 – Os clientes de estresse

Agora o outro lado: os contêineres que **disparam**. Eles rodam em **outra máquina** (ou outras), nunca no mesmo servidor dos WWZ.

Ferramentas usadas:

- **wwz-load run**: carga em taxa fixa (`--rps`) ou em conexões fixas (`--concurrency`), streaming e não-streaming, dialetos OpenAI e Anthropic. Mede TTFT, ITL e latência total no cliente;
- **wwz-load agents**: agentes multi-turno que recebem tool calls, executam ferramentas falsas e devolvem o resultado. É o que mais se parece com um Claude Code ou um OpenCode de verdade;
- **k6**: para o que o `wwz-load` não fala: Gemini, Responses API, `count_tokens`.

#### 10.1 – O script do k6

O k6 é genérico: a URL, o corpo e os headers vêm de variáveis de ambiente. Para criá-lo, execute:

```Bash
# diretorio do cliente e script generico de POST em taxa constante
mkdir -p /opt/wwz-cliente/k6 && cd /opt/wwz-cliente;
cat > k6/post.js <<'EOF'
import http from 'k6/http';
import { check } from 'k6';

const url = __ENV.URL;
const body = __ENV.BODY;
const headers = JSON.parse(__ENV.HEADERS);

export const options = {
  scenarios: {
    carga: {
      executor: 'constant-arrival-rate',
      rate: parseInt(__ENV.RPS || '100'),
      timeUnit: '1s',
      duration: __ENV.DURATION || '10s',
      preAllocatedVUs: 200,
      maxVUs: parseInt(__ENV.MAX_VUS || '5000'),
    },
  },
};

export default function () {
  const r = http.post(url, body, { headers: headers, timeout: '120s' });
  check(r, { '2xx': (x) => x.status >= 200 && x.status < 300 });
}
EOF
```

#### 10.2 – As variáveis

Aqui entram a **URL do roteador** e a **chave de API** de cada provedor. Os valores abaixo apontam direto para os WWZ (a linha de base, sem roteador). Para criar o arquivo, execute:

```Bash
# urls e chaves de cada provedor; troque pelas do roteador na secao 11
cat > .env <<'EOF'
WWZ_LOAD_IMAGE=white-wizard-load:stress
K6_IMAGE=grafana/k6:latest

OPENAI_URL=https://wwz-openai.example.com
OPENAI_KEY=wwz-key-01
ANTHROPIC_URL=https://wwz-anthropic.example.com
ANTHROPIC_KEY=wwz-key-02
OPENROUTER_URL=https://wwz-openrouter.example.com
OPENROUTER_KEY=wwz-key-03
OPENCODE_URL=https://wwz-opencode.example.com
OPENCODE_KEY=wwz-key-04
AZURE_URL=https://wwz-azure.example.com
AZURE_KEY=wwz-key-05
GEMINI_URL=https://wwz-gemini.example.com
GEMINI_KEY=wwz-key-01

# duracao de cada carga
DURATION=10m
# requisicoes por segundo de cada carga em taxa fixa
RPS=500
# prompts grandes custam mais, entao a taxa e menor
RPS_GRANDE=50
# conexoes simultaneas das cargas realista e lenta
CONC=1000
# agentes simultaneos por carga de agentes
AGENTES=200
# teto de requisicoes em voo por carga (acima disso o cliente descarta e conta em dropped)
MAX_INFLIGHT=200000
# cpus de cada conteiner cliente
LOAD_CPUS=2
EOF
printf 'PROMPT_GRANDE="%s"\n' "$(printf 'Resuma o texto a seguir em uma linha. %.0s' $(seq 1 400))" >> .env;
```

A última linha monta um prompt de uns 17 KB (400 repetições), para forçar o roteador a trafegar **corpos grandes**.

#### 10.3 – O compose do cliente

São **33 cargas**, agrupadas por *profile* (um por provedor, mais o `all`). Para criar o compose, execute:

```Bash
# cada servico e uma carga; os profiles escolhem quais sobem
cat > docker-compose.yml <<'EOF'
name: wwz-cliente

x-load: &load
  image: ${WWZ_LOAD_IMAGE}
  entrypoint: ["/usr/local/bin/wwz-load", "run"]
  restart: "no"
  network_mode: host
  read_only: true
  tmpfs: [/run, /tmp]
  security_opt: ["no-new-privileges:true"]
  cap_drop: [ALL]
  ulimits:
    nofile: {soft: 1048576, hard: 1048576}
  cpus: ${LOAD_CPUS:-2}
  mem_limit: 4g

x-agents: &agents
  <<: *load
  entrypoint: ["/usr/local/bin/wwz-load", "agents"]

x-k6: &k6
  image: ${K6_IMAGE}
  restart: "no"
  network_mode: host
  volumes: ["./k6:/s:ro"]
  command: run -q /s/post.js
  ulimits:
    nofile: {soft: 1048576, hard: 1048576}
  cpus: ${LOAD_CPUS:-2}
  mem_limit: 4g

services:
  # ---------------- OpenAI: /v1/chat/completions ----------------
  openai-stream:
    <<: *load
    profiles: [openai, all]
    command: >-
      --target ${OPENAI_URL} --key ${OPENAI_KEY} --rps ${RPS} --duration ${DURATION} --max-inflight ${MAX_INFLIGHT} --timeout 120s --progress 10s
  openai-sync:
    <<: *load
    profiles: [openai, all]
    command: >-
      --target ${OPENAI_URL} --key ${OPENAI_KEY} --stream=false --rps ${RPS} --duration ${DURATION} --max-inflight ${MAX_INFLIGHT} --timeout 120s --progress 10s
  openai-realista:
    <<: *load
    profiles: [openai, all]
    command: >-
      --target ${OPENAI_URL} --key ${OPENAI_KEY} --model wwz-realistic --concurrency ${CONC} --duration ${DURATION} --timeout 120s --progress 10s
  openai-lento:
    <<: *load
    profiles: [openai, all]
    command: >-
      --target ${OPENAI_URL} --key ${OPENAI_KEY} --model wwz-slow --concurrency ${CONC} --duration ${DURATION} --timeout 120s --progress 10s
  openai-flaky:
    <<: *load
    profiles: [openai, all]
    command: >-
      --target ${OPENAI_URL} --key ${OPENAI_KEY} --model wwz-flaky --rps ${RPS} --duration ${DURATION} --max-inflight ${MAX_INFLIGHT} --timeout 120s --progress 10s
  openai-queda:
    <<: *load
    profiles: [openai, all]
    command: >-
      --target ${OPENAI_URL} --key ${OPENAI_KEY} --model wwz-outage --rps ${RPS} --duration ${DURATION} --max-inflight ${MAX_INFLIGHT} --timeout 120s --progress 10s
  openai-caos:
    <<: *load
    profiles: [openai, all]
    command: >-
      --target ${OPENAI_URL} --key ${OPENAI_KEY} --rps ${RPS} --duration ${DURATION} --max-inflight ${MAX_INFLIGHT} --timeout 120s --progress 10s
      --header 'x-wwz-chaos-rate: 30'
      --header 'x-wwz-chaos-types: rate_limit,overloaded,server_error,bad_gateway,gateway_timeout'
      --header 'x-wwz-chaos-mid-stream-rate: 10'
      --header 'x-wwz-chaos-mid-stream-types: stream_truncated,stream_error_event'
  openai-prompt-grande:
    <<: *load
    profiles: [openai, all]
    command: >-
      --target ${OPENAI_URL} --key ${OPENAI_KEY} --prompt "${PROMPT_GRANDE}" --max-tokens 2048 --rps ${RPS_GRANDE} --duration ${DURATION} --timeout 120s --progress 10s
  openai-agentes:
    <<: *agents
    profiles: [openai, all]
    command: >-
      --target ${OPENAI_URL} --key ${OPENAI_KEY} --agents ${AGENTES} --profile mixed --turns 5 --tool-prob 60 --duration ${DURATION} --timeout 120s --progress 10s
  openai-responses:
    <<: *k6
    profiles: [openai, all]
    environment:
      URL: ${OPENAI_URL}/v1/responses
      BODY: '{"model":"wwz-fast","input":"oi","max_output_tokens":64}'
      HEADERS: '{"content-type":"application/json","authorization":"Bearer ${OPENAI_KEY}"}'
      RPS: ${RPS}
      DURATION: ${DURATION}

  # ---------------- Anthropic: /v1/messages ----------------
  anthropic-stream:
    <<: *load
    profiles: [anthropic, all]
    command: >-
      --target ${ANTHROPIC_URL} --protocol anthropic --key ${ANTHROPIC_KEY} --rps ${RPS} --duration ${DURATION} --max-inflight ${MAX_INFLIGHT} --timeout 120s --progress 10s
  anthropic-sync:
    <<: *load
    profiles: [anthropic, all]
    command: >-
      --target ${ANTHROPIC_URL} --protocol anthropic --key ${ANTHROPIC_KEY} --stream=false --rps ${RPS} --duration ${DURATION} --max-inflight ${MAX_INFLIGHT} --timeout 120s --progress 10s
  anthropic-realista:
    <<: *load
    profiles: [anthropic, all]
    command: >-
      --target ${ANTHROPIC_URL} --protocol anthropic --key ${ANTHROPIC_KEY} --model wwz-realistic --concurrency ${CONC} --duration ${DURATION} --timeout 120s --progress 10s
  anthropic-caos:
    <<: *load
    profiles: [anthropic, all]
    command: >-
      --target ${ANTHROPIC_URL} --protocol anthropic --key ${ANTHROPIC_KEY} --rps ${RPS} --duration ${DURATION} --max-inflight ${MAX_INFLIGHT} --timeout 120s --progress 10s
      --header 'x-wwz-chaos-rate: 30'
      --header 'x-wwz-chaos-types: rate_limit,overloaded,server_error,gateway_timeout'
      --header 'x-wwz-chaos-mid-stream-rate: 10'
      --header 'x-wwz-chaos-mid-stream-types: stream_truncated,stream_error_event'
  anthropic-agentes:
    <<: *agents
    profiles: [anthropic, all]
    command: >-
      --target ${ANTHROPIC_URL} --protocol anthropic --key ${ANTHROPIC_KEY} --agents ${AGENTES} --profile mixed --turns 5 --tool-prob 60 --duration ${DURATION} --timeout 120s --progress 10s
  anthropic-contagem:
    <<: *k6
    profiles: [anthropic, all]
    environment:
      URL: ${ANTHROPIC_URL}/v1/messages/count_tokens
      BODY: '{"model":"wwz-fast","messages":[{"role":"user","content":"oi"}]}'
      HEADERS: '{"content-type":"application/json","x-api-key":"${ANTHROPIC_KEY}","anthropic-version":"2023-06-01"}'
      RPS: ${RPS}
      DURATION: ${DURATION}

  # ---------------- OpenRouter: /api/v1 (modelo com autor) ----------------
  openrouter-stream:
    <<: *load
    profiles: [openrouter, all]
    command: >-
      --target ${OPENROUTER_URL} --path /api/v1/chat/completions --model white-wizard/wwz-fast --key ${OPENROUTER_KEY} --rps ${RPS} --duration ${DURATION} --max-inflight ${MAX_INFLIGHT} --timeout 120s --progress 10s
  openrouter-sync:
    <<: *load
    profiles: [openrouter, all]
    command: >-
      --target ${OPENROUTER_URL} --path /api/v1/chat/completions --model white-wizard/wwz-fast --key ${OPENROUTER_KEY} --stream=false --rps ${RPS} --duration ${DURATION} --max-inflight ${MAX_INFLIGHT} --timeout 120s --progress 10s
  openrouter-messages:
    <<: *load
    profiles: [openrouter, all]
    command: >-
      --target ${OPENROUTER_URL} --protocol anthropic --path /api/v1/messages --model white-wizard/wwz-fast --key ${OPENROUTER_KEY} --rps ${RPS} --duration ${DURATION} --max-inflight ${MAX_INFLIGHT} --timeout 120s --progress 10s
  openrouter-caos:
    <<: *load
    profiles: [openrouter, all]
    command: >-
      --target ${OPENROUTER_URL} --path /api/v1/chat/completions --model white-wizard/wwz-fast --key ${OPENROUTER_KEY} --rps ${RPS} --duration ${DURATION} --max-inflight ${MAX_INFLIGHT} --timeout 120s --progress 10s
      --header 'x-wwz-chaos-rate: 30'
      --header 'x-wwz-chaos-types: rate_limit,overloaded,server_error,bad_gateway'
      --header 'x-wwz-chaos-mid-stream-rate: 10'
      --header 'x-wwz-chaos-mid-stream-types: stream_truncated,stream_error_event'
  openrouter-responses:
    <<: *k6
    profiles: [openrouter, all]
    environment:
      URL: ${OPENROUTER_URL}/api/v1/responses
      BODY: '{"model":"white-wizard/wwz-fast","input":"oi","max_output_tokens":64}'
      HEADERS: '{"content-type":"application/json","authorization":"Bearer ${OPENROUTER_KEY}"}'
      RPS: ${RPS}
      DURATION: ${DURATION}

  # ---------------- OpenCode Go e Zen (exige x-opencode-session) ----------------
  opencode-go-chat:
    <<: *load
    profiles: [opencode, all]
    command: >-
      --target ${OPENCODE_URL} --path /zen/go/v1/chat/completions --key ${OPENCODE_KEY}
      --header 'x-opencode-session: ses_stress' --rps ${RPS} --duration ${DURATION} --max-inflight ${MAX_INFLIGHT} --timeout 120s --progress 10s
  opencode-go-messages:
    <<: *load
    profiles: [opencode, all]
    command: >-
      --target ${OPENCODE_URL} --protocol anthropic --path /zen/go/anthropic/v1/messages --key ${OPENCODE_KEY}
      --header 'x-opencode-session: ses_stress' --rps ${RPS} --duration ${DURATION} --max-inflight ${MAX_INFLIGHT} --timeout 120s --progress 10s
  opencode-zen-chat:
    <<: *load
    profiles: [opencode, all]
    command: >-
      --target ${OPENCODE_URL} --path /zen/v1/chat/completions --key ${OPENCODE_KEY}
      --header 'x-opencode-session: ses_stress' --stream=false --rps ${RPS} --duration ${DURATION} --max-inflight ${MAX_INFLIGHT} --timeout 120s --progress 10s
  opencode-caos:
    <<: *load
    profiles: [opencode, all]
    command: >-
      --target ${OPENCODE_URL} --path /zen/go/v1/chat/completions --key ${OPENCODE_KEY}
      --header 'x-opencode-session: ses_stress' --rps ${RPS} --duration ${DURATION} --max-inflight ${MAX_INFLIGHT} --timeout 120s --progress 10s
      --header 'x-wwz-chaos-rate: 30'
      --header 'x-wwz-chaos-types: rate_limit,overloaded,server_error,bad_gateway'
      --header 'x-wwz-chaos-mid-stream-rate: 10'
      --header 'x-wwz-chaos-mid-stream-types: stream_truncated,stream_error_event'
  opencode-responses:
    <<: *k6
    profiles: [opencode, all]
    environment:
      URL: ${OPENCODE_URL}/zen/go/v1/responses
      BODY: '{"model":"wwz-fast","input":"oi","max_output_tokens":64}'
      HEADERS: '{"content-type":"application/json","authorization":"Bearer ${OPENCODE_KEY}","x-opencode-session":"ses_stress"}'
      RPS: ${RPS}
      DURATION: ${DURATION}

  # ---------------- Azure OpenAI (deployment = id do modelo) ----------------
  azure-deployment:
    <<: *load
    profiles: [azure, all]
    command: >-
      --target ${AZURE_URL} --path '/openai/deployments/wwz-fast/chat/completions?api-version=2024-10-21' --key ${AZURE_KEY} --rps ${RPS} --duration ${DURATION} --max-inflight ${MAX_INFLIGHT} --timeout 120s --progress 10s
  azure-v1:
    <<: *load
    profiles: [azure, all]
    command: >-
      --target ${AZURE_URL} --path /openai/v1/chat/completions --key ${AZURE_KEY} --stream=false --rps ${RPS} --duration ${DURATION} --max-inflight ${MAX_INFLIGHT} --timeout 120s --progress 10s
  azure-caos:
    <<: *load
    profiles: [azure, all]
    command: >-
      --target ${AZURE_URL} --path /openai/v1/chat/completions --key ${AZURE_KEY} --rps ${RPS} --duration ${DURATION} --max-inflight ${MAX_INFLIGHT} --timeout 120s --progress 10s
      --header 'x-wwz-chaos-rate: 30'
      --header 'x-wwz-chaos-types: rate_limit,overloaded,server_error,gateway_timeout'
      --header 'x-wwz-chaos-mid-stream-rate: 10'
      --header 'x-wwz-chaos-mid-stream-types: stream_truncated,stream_error_event'
  azure-responses:
    <<: *k6
    profiles: [azure, all]
    environment:
      URL: ${AZURE_URL}/openai/v1/responses
      BODY: '{"model":"wwz-fast","input":"oi","max_output_tokens":64}'
      HEADERS: '{"content-type":"application/json","api-key":"${AZURE_KEY}"}'
      RPS: ${RPS}
      DURATION: ${DURATION}

  # ---------------- Gemini (wwz-load nao fala este dialeto: k6) ----------------
  gemini-generate:
    <<: *k6
    profiles: [gemini, all]
    environment:
      URL: ${GEMINI_URL}/v1beta/models/wwz-fast:generateContent
      BODY: '{"contents":[{"role":"user","parts":[{"text":"oi"}]}]}'
      HEADERS: '{"content-type":"application/json","x-goog-api-key":"${GEMINI_KEY}"}'
      RPS: ${RPS}
      DURATION: ${DURATION}
  gemini-stream:
    <<: *k6
    profiles: [gemini, all]
    environment:
      URL: ${GEMINI_URL}/v1beta/models/wwz-fast:streamGenerateContent?alt=sse
      BODY: '{"contents":[{"role":"user","parts":[{"text":"oi"}]}]}'
      HEADERS: '{"content-type":"application/json","x-goog-api-key":"${GEMINI_KEY}"}'
      RPS: ${RPS}
      DURATION: ${DURATION}
  gemini-contagem:
    <<: *k6
    profiles: [gemini, all]
    environment:
      URL: ${GEMINI_URL}/v1beta/models/wwz-fast:countTokens
      BODY: '{"contents":[{"role":"user","parts":[{"text":"oi"}]}]}'
      HEADERS: '{"content-type":"application/json","x-goog-api-key":"${GEMINI_KEY}"}'
      RPS: ${RPS}
      DURATION: ${DURATION}

  # ---------------- Rampas ate o limite do roteador (so sob demanda) ----------------
  rampa-openai:
    <<: *load
    profiles: [rampa]
    command: >-
      --target ${OPENAI_URL} --key ${OPENAI_KEY} --ramp 100:50000:25m --step-duration 30s --max-inflight ${MAX_INFLIGHT} --timeout 120s --progress 10s
  rampa-anthropic:
    <<: *load
    profiles: [rampa]
    command: >-
      --target ${ANTHROPIC_URL} --protocol anthropic --key ${ANTHROPIC_KEY} --ramp 100:50000:25m --step-duration 30s --max-inflight ${MAX_INFLIGHT} --timeout 120s --progress 10s
EOF
```

O que cada carga faz:

- **\*-stream** e **\*-sync**: chat completions (ou messages) em taxa fixa, com e sem streaming SSE;
- **\*-realista**: conexões fixas com o modelo de latência de produção. Mede o roteador segurando `CONC` streams longos;
- **\*-lento**: conexões fixas com `wwz-slow`. Cada requisição vive mais de 10 s;
- **\*-flaky**: modelo com 5% de erros espontâneos;
- **openai-queda**: modelo `wwz-outage`, queda de 15 s a cada minuto;
- **\*-caos**: 30% das requisições com erro antes da resposta (429, 503, 500, 502, 504) e 10% com stream cortado ou com evento de erro no meio. Exige o repasse dos headers `x-wwz-*`. O 504 (`gateway_timeout`) só sai depois do `timeout_delay` do perfil de erros, que por padrão é 30 s, como um gateway de verdade: cabe no `--timeout 120s` dos clientes, mas segura essas requisições em voo por 30 s. Os headers `x-wwz-chaos-*` não mudam esse atraso; para um 504 rápido, ponha `timeout_delay` (por exemplo `1s`) no perfil de erros do modelo (specs 003 e 009);
- **openai-prompt-grande**: prompts de 17 KB, resposta de até 2048 tokens;
- **\*-agentes**: sessões de 5 turnos, perfis `coder`, `pesquisa` e `chat` em rodízio, com 60% de chance de tool call;
- **\*-responses**, **\*-contagem**, **gemini-\***: as rotas que o `wwz-load` não fala, pelo k6;
- **rampa-\***: sobe de 100 a 50 000 req/s em 25 minutos. Só sobe sob demanda (profile `rampa`).

## 11 – Apontando para o roteador

Trocar o alvo é trocar **as URLs e as chaves do `.env`**. O cliente sempre soma o caminho do provedor à URL base, então o roteador precisa atender estes caminhos (ou o mapeamento que você definiu para ele):

- **openai-\***: `POST {OPENAI_URL}/v1/chat/completions`, `Authorization: Bearer`; **openai-responses**: `/v1/responses`;
- **anthropic-\***: `POST {ANTHROPIC_URL}/v1/messages`, `x-api-key` e `anthropic-version`; **anthropic-contagem**: `/v1/messages/count_tokens`;
- **openrouter-\***: `/api/v1/chat/completions`, `/api/v1/messages` (dialeto Anthropic) e `/api/v1/responses`, com o modelo `white-wizard/wwz-fast`;
- **opencode-\***: `/zen/go/v1/chat/completions`, `/zen/go/anthropic/v1/messages`, `/zen/v1/chat/completions` e `/zen/go/v1/responses`, sempre com `x-opencode-session`;
- **azure-\***: `/openai/deployments/wwz-fast/chat/completions?api-version=2024-10-21`, `/openai/v1/chat/completions` e `/openai/v1/responses`;
- **gemini-\***: `/v1beta/models/wwz-fast:generateContent`, `:streamGenerateContent?alt=sse` e `:countTokens`, com `x-goog-api-key`.

O roteador, por sua vez, precisa ter como **upstream** os nomes `https://wwz-*.example.com` com a chave de exemplo de cada um. Os modelos que ele deve conhecer são `wwz-fast`, `wwz-realistic`, `wwz-slow`, `wwz-flaky` e `wwz-outage` (e `white-wizard/wwz-fast` para o OpenRouter).

Para apontar os clientes para o roteador, edite as seis URLs e as seis chaves. Exemplo com `sed`, para um roteador em `https://roteador.example.com` que usa a chave `rk-teste`:

```Bash
# troca as urls e as chaves de uma vez (ajuste o prefixo de cada provedor se o seu roteador usar paths diferentes)
cd /opt/wwz-cliente;
sed -i -E 's#^(OPENAI|ANTHROPIC|OPENROUTER|OPENCODE|AZURE|GEMINI)_URL=.*#\1_URL=https://roteador.example.com#; s#^(OPENAI|ANTHROPIC|OPENROUTER|OPENCODE|AZURE|GEMINI)_KEY=.*#\1_KEY=rk-teste#' .env;
grep -E '_(URL|KEY)=' .env;
    # OPENAI_URL=https://roteador.example.com
    # OPENAI_KEY=rk-teste
    # ...
```

Recomendo fazer a **rodada de linha de base primeiro**, com o `.env` apontando direto para os WWZ. Depois repita com o roteador no meio. A diferença entre as duas rodadas é o custo do roteador. Sem a linha de base, qualquer número é palpite.

## 12 – Disparando

Para listar as cargas que existem no compose, execute:

```Bash
# nomes de todos os servicos, inclusive os da rampa
cd /opt/wwz-cliente && docker compose --profile all --profile rampa config --services | sort | tr '\n' ' ';
    # anthropic-agentes anthropic-caos anthropic-contagem ... rampa-anthropic rampa-openai
```

Para um aquecimento de 30 segundos só com o OpenAI, execute:

```Bash
# DURATION do shell vence o do .env
cd /opt/wwz-cliente && DURATION=30s docker compose --profile openai up;
```

Para ver o relatório de uma carga já terminada, execute:

```Bash
# o relatorio do wwz-load sai no fim do log do servico
docker compose logs --no-log-prefix openai-stream | tail -14;
    # total: 15000 requests in 30000 ms, 500 req/s (500 ok/s)
    #   ok 15000  errors 0 (0%)  dropped 0
    #   ...
    #             ms  count   mean    p50    p90    p99    max
    #           ttft  15000   ...
```

Para disparar **tudo ao mesmo tempo**, por 10 minutos, execute:

```Bash
# 33 cargas em paralelo: todos os provedores, todos os modos
cd /opt/wwz-cliente && docker compose --profile all up -d;
```

Para disparar apenas um provedor, troque `all` pelo nome do profile (`openai`, `anthropic`, `openrouter`, `opencode`, `azure` ou `gemini`):

```Bash
# so o anthropic
docker compose --profile anthropic up -d;
```

Para acompanhar os que ainda estão rodando, execute:

```Bash
# quem terminou aparece como Exited (0)
docker compose --profile all ps -a --format 'table {{.Service}}\t{{.Status}}';
```

Para **interromper tudo** na hora (o `wwz-load` imprime o relatório parcial ao receber o sinal), execute:

```Bash
# SIGTERM: para as partidas, espera as requisicoes em voo e imprime o relatorio
docker compose --profile all --profile rampa stop;
```

## 13 – Estresse extremo

#### 13.1 – Subindo a taxa

Para dobrar a taxa de todas as cargas, execute:

```Bash
# RPS do shell vence o do .env
RPS=1000 docker compose --profile all up -d;
```

#### 13.2 – Multiplicando os clientes

Um contêiner `wwz-load` gera a taxa que as CPUs dele aguentam (`LOAD_CPUS`). Para multiplicar uma carga sem copiar serviço, execute:

```Bash
# 8 conteineres openai-stream, cada um com RPS requisicoes por segundo (8 x 500 = 4000 req/s)
docker compose --profile openai up -d --scale openai-stream=8;
```

**CUIDADO**: o `--scale` multiplica a taxa. A taxa total de uma carga é `RPS` vezes o número de réplicas.

#### 13.3 – Descobrindo o limite

As cargas `rampa-*` sobem a taxa degrau a degrau (30 s por degrau) de 100 a 50 000 req/s. O ponto em que os erros aparecem ou a latência explode é o **limite do roteador**. Para disparar a rampa, execute:

```Bash
# 25 minutos subindo; o relatorio traz uma linha por degrau
docker compose --profile rampa up -d;
docker compose logs -f --no-log-prefix rampa-openai;
```

#### 13.4 – Várias máquinas clientes

O `wwz-load` também tem o modo distribuído (`controller` e `worker`), mas o jeito mais simples de multiplicar é **repetir o diretório `/opt/wwz-cliente`** em outras máquinas e subir os mesmos profiles. Cada máquina gera a própria carga, e o `top` do servidor soma tudo.

#### 13.5 – Afinando o kernel do cliente

Com dezenas de milhares de conexões por máquina, as portas efêmeras acabam antes do roteador. Em cada máquina cliente Linux, execute:

```Bash
# mais portas efemeras, reuso de conexoes em time-wait e fila de accept maior
sysctl -w net.ipv4.ip_local_port_range="1024 65535";
sysctl -w net.ipv4.tcp_tw_reuse=1;
sysctl -w net.core.somaxconn=65535;
sysctl -w fs.file-max=2000000;
```

## 14 – Lendo o resultado

Cada relatório do `wwz-load` traz o que interessa:

- **ok / errors / dropped**: respostas boas, erros e partidas **descartadas pelo cliente**. `dropped` alto significa que o cliente saturou (ou `MAX_INFLIGHT` baixo), não que o roteador falhou;
- **ttft**: tempo até o primeiro token. Compare com a linha de base: a diferença é o que o roteador adicionou na frente;
- **itl**: intervalo entre tokens. Se subir no roteador, ele está bufferizando o streaming;
- **e2e**: tempo total da requisição;
- **schedule lag**: atraso entre a hora agendada e o envio real. Se crescer, o cliente não acompanha a taxa pedida;
- **errors_by_type**: classes de erro (`http_429`, `http_503`, `stream_truncated`, `timeout`, `connect`). Nas cargas `*-caos` e `*-flaky` **há erro de propósito**: o que importa é o roteador reagir (retry, failover) e não devolver mais erros do que o simulador mandou.

Contas para conferir o roteador:

- Nas cargas **sem erro** (`*-stream`, `*-sync`, `*-realista`), o esperado é **0 erros**. Qualquer erro ali foi o roteador;
- Nas cargas **`*-caos`**, o WWZ erra 30%. Um roteador com retry decente devolve bem menos que isso ao cliente;
- No **`openai-queda`**, os 15 s de cada minuto com 503 devem ser absorvidos pelo failover do roteador, se ele tiver outro provedor para o mesmo modelo;
- No **`openai-lento`**, o número de conexões abertas no roteador deve ficar em torno de `CONC`. Se passar muito, ele está acumulando.

Para comparar os dois lados, o `top` no servidor dos WWZ mostra o que **chegou** (req/s, erros por tipo, conexões abertas), e o relatório do cliente mostra o que **voltou**. A diferença entre os dois é o roteador.

## 15 – Desmontando

Para parar as cargas e apagar os contêineres do cliente, execute:

```Bash
# derruba todos os clientes
cd /opt/wwz-cliente && docker compose --profile all --profile rampa down;
```

Para derrubar os servidores, execute:

```Bash
# derruba os seis wwz (nao ha volumes para apagar)
cd /opt/wwz-stress && docker compose down;
```

Os certificados ficam no armazenamento do certresolver do Traefik e são reaproveitados na próxima subida.

## Conclusão

Você tem seis provedores falsos no ar, com HTTPS de verdade, e 33 formas diferentes de maltratar um roteador. Recomendo começar com `DURATION=30s` e um provedor só, para conferir o caminho, e só depois soltar o `--profile all` com a duração cheia. Comece pela linha de base direto nos WWZ, repita com o roteador e, quando tudo estiver estável, ligue a rampa.

Agora é contigo. Use sua criatividade: mude os modelos, aumente o caos, some novos perfis de agentes e descubra onde o seu roteador quebra antes que um cliente de verdade descubra por você.

Terminamos por hoje!

Patrick Brandão, patrickbrandao@gmail.com

[right] “*O que não me mata, fortalece-me.*“
Friedrich Nietzsche
