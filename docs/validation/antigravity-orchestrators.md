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

## CPU da ponte ao procurar a conversa nova (28/12/2026)

A busca por chats novos passou a pular as pastas de `brain/` modificadas antes do início da delegação. Conta com cerca de 230 conversas, Windows, janela interativa, `--read-only`.

| Ponte | Pedido | Até achar a conversa | CPU da ponte | Resultado |
| --- | --- | --- | --- | --- |
| v0.3.0 (varredura igual à da v0.4.0) | `orchestrator neon`, `medium`, análise longa | 133 s | ~62 s (~47% de um núcleo) | Passou |
| commit `1e35f99` | `gemini-helium-low`, ler `go.mod` | 9,9 s | 0,23 s (~2% de um núcleo) | Passou em 14 s; CPU total 0,39 s |

As tarefas e os modelos são diferentes: compare o uso de CPU por segundo, não a duração. O tempo até o `agy` criar a conversa não depende desta correção.

## Limite do resumo devolvido (28/12/2026)

Binário do commit `9a449b7`, Windows, janela interativa, `delegate` síncrono, `gemini-helium-low`, `--read-only`. Tarefa: escrever 400 linhas numeradas e uma linha final.

| Onde | Tamanho | Conteúdo |
| --- | --- | --- |
| `event.summary` | 15.952 bytes | Até a linha 324, mais o aviso de corte |
| `summary_file` | 19.613 bytes | As 400 linhas, em ordem, e a linha final |

O JSON trouxe `summary_truncated: true` e `summary_bytes: 19612` (o arquivo termina com uma quebra de linha a mais). O modelo observado foi o pedido, e a delegação terminou em 49 s. `collect` só atende delegações com `--detach`; nesse modo, o corte foi testado apenas com resultado fictício.

## Fila por provedor (29/12/2026)

Binário do commit `6fc7578`, Windows, janela interativa, `gemini-helium-low`, `--read-only`, `--max-parallel 1`. Duas delegações síncronas pedidas com 2 s de diferença, cada uma para ler uma informação de `go.mod`.

| Evento | Tarefa A | Tarefa B |
| --- | --- | --- |
| Pedida | 00:43:57 | 00:43:59 |
| Entrou na fila | não | 00:44:00 |
| Começou (vaga obtida) | 00:43:58 | 00:44:38, após 39 s na fila |
| Janela aberta | 00:44:09 | 00:44:56 |
| Turno concluído | 00:44:37 | 00:45:23 |

As duas respostas estavam corretas, com o modelo pedido e `inference_calls_during_wait: 0`. B avisou no `stderr` que estava na fila e só abriu a janela depois do fim de A. A janela de A continuou aberta e não ocupou vaga.
