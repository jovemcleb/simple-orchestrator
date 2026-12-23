# Antigravity — Helium, Carbon e esforço nos Orchestrators

Data: 23/12/2026. CLI `agy` 1.6.3, conta pessoal. Tarefas sem dados de negócio, em pastas temporárias. "Observado" vem do campo `model` do `transcript.jsonl`, não do modelo pedido.

## Como a CLI recebe o esforço

Ensaios diretos com `agy -p`, sem a ponte:

| `--model` | `orchestrator` em `--settings` (planner / executor) | Observado |
| --- | --- | --- |
| `gemini-pro-orchestrator-neon` | `gemini-4-neon-low` / `gemini-helium-low` (slugs) | `gemini-4-neon-high`: **ignorado sem aviso** |
| `gemini-pro-orchestrator` | `gemini-4-carbon-low` / `gemini-helium-low` (slugs) | `gemini-4-neon-high`: **nem Carbon, nem low** |
| `gemini-pro-orchestrator-neon` | `Gemini Neon (Low)` / `Gemini Helium (Low)` (rótulos) | `gemini-4-neon-low`; com tarefa de escrita, `gemini-4-neon-low -> gemini-helium-low` |
| `gemini-pro-orchestrator` | `Gemini Carbon (Low)` / `Gemini Helium (Low)` (rótulos) | `gemini-4-carbon-low` |

No `stream-json`, o único `model` é o eco do pedido no evento `init`. Ele não prova qual modelo respondeu.

## Delegações pela ponte

Binário compilado desta versão, chamado do terminal com uma sessão de maestra fictícia. Todas com `inference_calls_during_wait: 0`.

| Pedido | Modo | Observado | Resultado |
| --- | --- | --- | --- |
| `orchestrator neon`, `medium`, criar dois arquivos | janela | `gemini-4-neon-medium -> gemini-helium-medium` | Passou em 152 s; arquivos criados |
| `orchestrator carbon`, `low` | janela | `gemini-4-carbon-low` | Passou em 143 s |
| `orchestrator carbon`, sem esforço, criar dois arquivos | janela | `gemini-4-carbon-high -> gemini-helium-high` | Passou em 126 s; arquivos criados |
| padrão (sem modelo) | janela | `gemini-helium-medium` | Passou em 163 s |
| `orchestrator neon`, `low` | sem tela | `gemini-4-neon-low` | Passou em 128 s |
| `orchestrator carbon`, `xhigh` | — | — | Recusado antes de abrir a CLI, com a lista de níveis aceitos |

As delegações com janela do Neon, do Carbon em `low` e do padrão rodaram ao mesmo tempo; a do Carbon sem esforço rodou depois, sozinha. O ensaio sem tela usou `--skip-headless-mcp=false`, para não mexer na configuração global de MCP.

## Não coberto

- `orchestrator argon`: `agy models` não o oferece nesta conta. A ponte manteve o comportamento anterior.
- Demora: as respostas levaram de 1,5 a 3,5 minutos. Os logs mostram MCPs globais (browsermcp, context7, playwright) ainda conectando depois de 90 s; a relação não foi isolada.

## Queda durante o isolamento de MCPs (23/12/2026)

Delegação sem tela com a configuração real (três servidores). A ponte foi encerrada à força com `taskkill /T /F` cerca de 3 s depois de esvaziar a lista.

| Momento | Servidores | Cópia em disco | Trava |
| --- | --- | --- | --- |
| Antes | 3 | não | não |
| Durante a tarefa | 0 | sim | sim |
| Depois da queda | 0 | sim | não (removida pelo Windows) |
| Depois da delegação seguinte | 3, SHA-256 igual ao inicial | não | não |

A delegação seguinte passou em 15 s, sem intervenção.