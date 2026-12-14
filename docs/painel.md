# Painel (wwz-panel)

O `wwz-panel` é o painel de operação do cluster: usuários, auditoria, uso, bloqueios e políticas, por cima do Valkey e da API admin do `wwz`. Contrato completo na [spec 016](../specs/016-painel.md); backup e restauração em [painel-backup.md](painel-backup.md).

```sh
wwz-panel serve                       # lê WWZ_PANEL_* e, se existir, o panel.yaml
wwz-panel serve --config panel.yaml --listen :8100
```

As chamadas ao admin podem ser canceladas pela desconexão do cliente. O painel ainda tenta registrar o resultado da ação no SQLite com prazo próprio de 5 s.

Em `/api/v1/usage/series`, as quatro séries têm 60 pontos alinhados pelo início do intervalo. Uma lacuna no Prometheus aparece como `null`. Se uma consulta falhar, o painel usa eventos para a janela inteira.

## Configuração por ambiente

Precedência: **flag > `WWZ_PANEL_*` > `panel.yaml` > padrão**. Todas as variáveis são opcionais; as que guardam segredo não têm campo no YAML.

| Variável | Campo do YAML | Padrão | Efeito |
| --- | --- | --- | --- |
| `WWZ_PANEL_CONFIG` | — | vazio | Caminho do `panel.yaml` (como `--config`) |
| `WWZ_PANEL_LISTEN` | `listen` | `:8100` | Endereço HTTP (como `--listen`) |
| `WWZ_PANEL_PUBLIC_URL` | `public_url` | vazio | URL externa; base do redirect OIDC. Com `https://`, o cookie leva `Secure` |
| `WWZ_PANEL_DB` | `db` | `panel.db` | Arquivo SQLite (na imagem, `/data/panel.db`) |
| `WWZ_PANEL_BACKUP_DIR` | `backup.dir` | vazio | Diretório dos snapshots; vazio desliga o backup agendado |
| `WWZ_PANEL_BACKUP_AT` | `backup.at` | `03:00` | Horário UTC (HH:MM) do snapshot diário |
| `WWZ_PANEL_BACKUP_KEEP` | `backup.keep` | `7` | Snapshots retidos |
| `WWZ_PANEL_RETENTION_DAYS` | `retention_days` | `7` | Retenção de `events` em dias inteiros de 1 a 106751. Fora da faixa, o painel recusa a configuração antes da purga |
| `WWZ_PANEL_VALKEY_ADDR` (senão `WWZ_VALKEY_ADDR`) | `valkey.addr` | vazio | Lista `host:porta` separada por vírgula; vazio = modo sem Valkey |
| `WWZ_PANEL_VALKEY_PASSWORD` (senão `WWZ_VALKEY_PASSWORD`) | — | vazio | Senha do Valkey |
| `WWZ_PANEL_VALKEY_PREFIX` | `valkey.prefix` | `wwz` | Mesmo valor de `store.prefix` do wwz |
| `WWZ_PANEL_VALKEY_CLUSTER` | `valkey.cluster` | `false` | Valkey Cluster (booleano) |
| `WWZ_PANEL_WWZ_ADMIN_URL` | `wwz.admin_url` | `http://127.0.0.1:9000` | Control plane do wwz (uma instância ou o balanceador do admin) |
| `WWZ_ADMIN_TOKEN` | — | vazio | Bearer do control plane do wwz (o mesmo do `wwz`) |
| `WWZ_PANEL_PROMETHEUS_URL` | `prometheus.url` | vazio | Base da HTTP API do Prometheus; vazio = gráficos por `/admin/stats` |
| `WWZ_PANEL_SESSION_KEY` | — | gerada | Chave HMAC do cookie (>= 32 bytes); vazia = gerada no primeiro boot e guardada em `settings` |
| `WWZ_PANEL_SESSION_TTL` | `session.ttl` | `12h` | Expiração deslizante. Renova no primeiro acesso após metade do TTL ou 30 s, o que vier primeiro. O SQLite guarda os instantes em milissegundos. |
| `WWZ_PANEL_ADMIN_USER` | — | `admin` | Usuário do bootstrap (ADR 0005) |
| `WWZ_PANEL_ADMIN_PASSWORD` | — | gerada | Senha do bootstrap; vazia = gerada e logada uma única vez. Ignorada quando já há usuários |
| `WWZ_PANEL_API_TOKEN` | — | vazio | Bearer de automação em `/api/v1` (age como `operator`, auditado como `api-token`); vazio desliga |
| `WWZ_PANEL_OIDC_CLIENT_SECRET` | — | vazio | Segredo do cliente OIDC (issuer e client id ficam no YAML) |
| `WWZ_PANEL_LOG_LEVEL` | `log_level` | `info` | `debug`, `info`, `warn`, `error` (slog JSON) |
| `WWZ_PANEL_TRUSTED_PROXIES` | `trusted_proxies` | vazio | Proxies confiáveis (CIDR ou IP, separados por vírgula); vazio = nenhum. Ver abaixo |

Valor inválido (inteiro, booleano, duração ou proxy) aborta o boot com o nome da variável. Segredos (senhas, chave de sessão, tokens, segredo OIDC) nunca vão para o YAML nem para o log.

### Usuários do `panel.yaml`

Os usuários de `users:` entram no banco a cada boot (origem `yaml`). Trocar o `password_hash` ou o `role` de um deles derruba as sessões abertas dele. Tirar um usuário da lista o desativa no boot seguinte: as sessões dele são revogadas, o login devolve 401 e o log mostra `usuário removido do panel.yaml desativado`; recolocá-lo na lista o reativa. Isso só acontece quando o `panel.yaml` é carregado e tem a chave `users` (`users: []` desativa todos os do YAML). Subir sem `panel.yaml`, ou com um arquivo sem `users`, não desativa ninguém. O operador do bootstrap e os usuários OIDC não são afetados. A sessão expira só por inatividade (`session.ttl`, deslizante): uma aba aberta a mantém viva enquanto o usuário estiver ativo.

### IP do cliente atrás de proxy

O limite de login (10 tentativas por minuto por IP), `sessions.ip` e `audit.ip` usam o IP do cliente. Por padrão é o endereço da conexão TCP. Atrás de um proxy reverso (Traefik, Nginx, haproxy em `mode http`) esse endereço é sempre o do proxy: todos os visitantes dividem o mesmo limite, e quem erra 10 senhas num minuto impede o login de todos. Para usar o cliente real, liste a rede do proxy:

```sh
WWZ_PANEL_TRUSTED_PROXIES=192.0.2.0/24 wwz-panel serve    # ou trusted_proxies: [...] no panel.yaml
```

Só quando a conexão vem de um endereço da lista o painel lê `X-Forwarded-For` (da direita para a esquerda, até o primeiro endereço fora da lista) e, na falta dele, `X-Real-IP`; de qualquer outro endereço esses headers são ignorados. Diferente do `wwz`, a lista vazia não confia em ninguém, nem nas faixas privadas, e `TRUSTED_PROXIES` não é lida: num painel exposto direto numa LAN, um cliente dessa rede poderia forjar o IP gravado na auditoria. Liste só a rede do proxy, não a LAN inteira.
