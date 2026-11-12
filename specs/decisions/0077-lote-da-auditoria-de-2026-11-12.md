# 0077 — Lote da auditoria de 2026-11-12

Status: provisória (revisar nos gatilhos abaixo)
Data: 2026-11-12
Origem: decisões tomadas ao corrigir os achados da auditoria estática de 2026-11-12 (relatórios em `tasks/`, um por achado). Princípio: [ADR 0042](0042-fidelidade-total-ao-provedor-real.md) (o wwz não inventa recusa que o provedor real não dá; o que não foi conferido fica marcado na spec 006).

Cada correção que precisou tomar uma decisão ainda não coberta por spec ou ADR acrescenta um item numerado em "Decisões", a consequência em "Consequências" e o próprio gatilho em "Gatilhos de revisão".

## Decisões
1. **A conferência `strict` desce no máximo 32 níveis e aceita o que estiver além (relatório 458).** A conferência das regras do Structured Outputs (`openai` e `azure`, spec 004) parte da raiz do schema e desce até 32 níveis abaixo dela; cada `properties.<nome>`, `items`, `anyOf[<i>]`, `$defs.<nome>` e `definitions.<nome>` conta um nível. Além do teto ela para de descer e não acusa nada: o schema é aceito como veio. Motivo do teto: a conferência roda antes da chave, e cada nível varre o subdocumento inteiro, então sem teto o custo é profundidade × tamanho do corpo. Motivo de aceitar: o limite real de aninhamento do Structured Outputs e o status, o `code` e o texto do erro não foram conferidos, e uma recusa inventada seria desvio do real (ADR 0042). O valor 32 é escolha do wwz, com folga sobre os schemas das fixtures (o mais fundo de `testdata/real/` tem 3 níveis). Junto, a análise de schemas do cliente (esta conferência e a contagem de tokens das tools, spec 007) deixa de copiar o subdocumento a cada nível, e a conferência deixa de montar o texto do caminho antes de haver erro. O que fica garantido (números na spec 014): na conferência, tempo limitado a um número fixo de varreduras do schema por nível, até 33 níveis, e uma entrada de memória por membro dos objetos percorridos; na contagem de tokens, tempo linear no schema e uma árvore com um nó por valor JSON (memória linear, com fator alto). A contagem de tokens não ganha teto nem recusa, e o resultado dela não muda.

## Consequências
- Item 1: um schema estrito com erro abaixo do 32º nível é aceito pelo wwz; se o real recusa schemas tão fundos, é uma divergência conhecida, registrada na spec 006 ("Não conferidos no real", OpenAI). Specs 004, 006 e 014 atualizadas.

## Gatilhos de revisão
- Item 1: gravar no real (`testdata/real/openai/validation/`) o limite de aninhamento de um schema `strict: true` e o status, o `code` e o texto do erro; com a fixture, rever o teto e o que o wwz responde além dele.
