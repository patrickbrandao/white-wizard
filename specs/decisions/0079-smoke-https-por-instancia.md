# 0079 — HTTPS por instância de produção

Status provisório em 2026-12-13. Atualiza a ADR 0017 quanto aos nomes HTTPS.

## Contexto
O Compose passou a publicar também cada uma das sete instâncias de papel na porta interna 8000. Os quatro nomes originais não exercitam esses roteadores.

## Decisão
Deploy e smoke HTTPS exigem os onze nomes de `autor/prod.env`. A validação antecede o acesso a credenciais. As rotas de falhas, latência e indisponibilidade são sondas de roteamento. O modo estrito continua na porta TCP 8008.

## Consequências
Configurações anteriores precisam dos sete nomes adicionais. Os modos exclusivos de portas e Claude Code continuam independentes de HTTPS. Rever se o conjunto de roteadores mudar.
