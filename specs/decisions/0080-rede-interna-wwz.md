# 0080 — Sub-rede interna do WWZ

Status provisório em 2026-12-14. Atualiza os endereços das ADRs 0074 (item 19) e 0076 (item 6).

## Contexto

O Docker recusou a criação de `wwz-internal` por sobreposição com uma rede existente. O proxy em modo host precisa de endereços fixos para encaminhar as portas diretas.

## Decisão

Reservar `198.18.130.0/25` para o projeto. Manter os finais .11 a .18 no Compose e nos dois modelos de HAProxy. As portas 8004 e 8008 continuam apontando para a mesma instância Anthropic em `198.18.130.15:8000`.

## Operação

Conferir se a faixa está livre antes de criar a rede. Quem usa configuração própria de HAProxy deve atualizar somente os destinos do WWZ. Em uma instalação com a rede antiga ativa, programar a recriação da rede do projeto com `down` sem `--purge` antes de sincronizar e subir a nova configuração. Preservar os volumes e as redes externas.
