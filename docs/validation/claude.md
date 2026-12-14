# T10 — Validação do adaptador Claude Code

Data: 14/12/2026  
Estado: **T10 concluída** (todos os ensaios da matriz obrigatória de `CONTRIBUTING.md` passaram, incluindo trava de sessão aberta, `wt.exe` com fallback WMI e probe Go puro no Antigravity).

## Ambiente observado

- Executável: `C:\Users\Caleb Lima\.local\bin\claude.exe`
- Versão: `2.1.346 (Claude Code)`
- Autenticação (`claude auth status`): `loggedIn: true`, `authMethod: "claude.ai"`, `apiProvider: "firstParty"`, `planTier: "pro"`.

## Flags mapeadas (`claude --help`)

| Capacidade | Flag / Forma | Observação |
| --- | --- | --- |
| Modo sem tela (stream JSONL) | `-p --output-format stream-json --verbose` | `--verbose` é necessário junto com `stream-json` no `-p`. |
| Modelo | `--model <model>` | Aceita apelidos (`sonnet`, `opus`, `fable`) ou nome completo (ex.: `claude-sonnet-5-5`). |
| Esforço | `--effort <level>` | Valores aceitos: `low`, `medium`, `high`, `xhigh`, `max`. |
| Sessão nova explícita | `--session-id <uuid>` | Exige UUID válido. |
| Continuar sessão existente | `-r, --resume <id>` | Aceita UUID da sessão ou nome. |
| Nome da sessão | `-n, --name <name>` | Exibido no seletor `/resume` e título do terminal. |
| Permissões | `--permission-mode <mode>` | `acceptEdits`, `auto`, `bypassPermissions`, `manual`, `dontAsk`, `plan`. |
| Restrição de ferramentas | `--tools <tools...>` / `--disallowedTools <tools...>` | **Atenção:** opções variádicas (`<tools...>`); veja armadilhas abaixo. |
| Pasta de trabalho | `cmd.Dir` (cwd) + `--add-dir` | Claude grava a sessão na subpasta correspondente ao `cwd`. |

## Evidências do Probe 1 (headless `stream-json` + persistência)

Comando executado em diretório temporário isolado (`%TEMP%\myo-claude-spike`), enviando o prompt pelo `stdin`:

```powershell
"Responda apenas MYO_CLAUDE_SPIKE_OK" | claude -p --output-format stream-json --verbose --model sonnet --effort low --session-id $sid --permission-mode plan
```

- **Saída e código**: `exit_code = 0`, `session_id = 07ac7d1a-cb5f-4a93-8251-af40edcba28b`, `result = "MYO_CLAUDE_SPIKE_OK"`, `duration_ms = 27445` (`duration_api_ms = 1552`).
- **Sequência de eventos em `stdout` (`stream-json`)**:
  1. `type: "system"`, `subtype: "hook_started"` / `"hook_progress"` / `"hook_response"` (`SessionStart:startup`, incluindo `superpowers` e hook local do Orca).
  2. `type: "system"`, `subtype: "init"`: informa `session_id`, `cwd`, `model` (`"claude-sonnet-5-5"`), `permissionMode` (`"plan"`), `claude_code_version` (`"2.1.346"`), `mcp_servers`.
  3. `type: "assistant"`: `message.model = "claude-sonnet-5-5"`, `message.content = [{"type":"text","text":"MYO_CLAUDE_SPIKE_OK"}]`, `message.usage`.
  4. `type: "rate_limit_event"`.
  5. `type: "result"`: `subtype: "success"`, `is_error: false`, `stop_reason: "end_turn"`, `terminal_reason: "completed"`, `num_turns: 1`, `result: "MYO_CLAUDE_SPIKE_OK"`, `total_cost_usd: 0.1021992`, `usage` e `modelUsage["claude-sonnet-5-5"]` (`inputTokens: 2`, `outputTokens: 21`, `cacheReadInputTokens: 15412`, `cacheCreationInputTokens: 25111`).
- **Arquivo de sessão gravado em disco**:
  - Caminho: `~/.claude/projects/C--Users-Caleb-Lima-AppData-Local-Temp-myo-claude-spike/07ac7d1a-cb5f-4a93-8251-af40edcba28b.jsonl` (`344781` bytes).
  - Regra observada de codificação do `cwd` no Windows: `:`, `\`, `/` e espaço são convertidos para `-` (ex.: `C:\Users\Caleb Lima\...` → `C--Users-Caleb-Lima-...`). Como fallback seguro, o adaptador pode procurar `<sessionId>.jsonl` em `~/.claude/projects/*/`.
  - Eventos principais no `.jsonl` da sessão para acompanhamento no modo interativo (R07):
    - `type: "assistant"` com `message.model` (ex.: `claude-sonnet-5-5`) e `message.stop_reason`: `"end_turn"` indica resposta final, enquanto `"tool_use"` indica passo intermediário de ferramenta (não deve encerrar o turno).
    - `type: "system"`, `subtype: "stop_hook_summary"` após a resposta final, seguido de `cost-state`.

## Evidências do Probe 2 (R04 — modelo inválido)

Comando executado com `--model modelo-inexistente-r04 --no-session-persistence`:

```powershell
"Responda apenas OK" | claude -p --output-format stream-json --verbose --model modelo-inexistente-r04 --permission-mode plan --no-session-persistence
```

- **Resultado**: `exit_code = 1`, **sem fallback silencioso**.
- **Detalhe crítico para o parser**: o evento final `type: "result"` ainda trouxe `"subtype": "success"`, porém com:
  - `"is_error": true`
  - `"terminal_reason": "api_error"`
  - `"api_error_status": 404`
  - `"api_error_type": "not_found_error"`
  - `"result": "There's an issue with the selected model (modelo-inexistente-r04)..."`
  - e a mensagem `assistant` veio com `"model": "<synthetic>"`, `"error": "model_not_found"`, `"is_api_error_message": true"`.
- **Implicação para R07/R04**: no adaptador `claude`, o sucesso nunca deve se basear apenas em `subtype == "success"` — é obrigatório validar `!is_error && terminal_reason == "completed"` e verificar `observed_model` (rejeitando `<synthetic>` ou modelo divergente do solicitado).

## Sessões abertas e modo interativo (`~/.claude/sessions/*.json`)

Inspeção de `~/.claude/sessions/<pid>.json` (de uma sessão ativa observada no ambiente) mostrou:

```json
{
  "pid": 16892,
  "sessionId": "a53c1b68-4b62-4d07-8e69-0a80b987d1ab",
  "cwd": "...",
  "startedAt": 1797271556551,
  "kind": "interactive",
  "entrypoint": "claude-desktop",
  "status": "idle",
  "statusUpdatedAt": 1797274867752
}
```

- Esse índice por PID permite verificar se uma sessão a ser retomada (`--worker-session` / `--worker-chat`) já está aberta em outro processo ativo (checando `pid` vivo + `sessionId`) antes de abrir o worker.

## Armadilhas descobertas para a implementação (T10)

1. **Opções variádicas (`--tools <tools...>`, `--allowedTools <tools...>`, `--disallowedTools <tools...>`)**: se passadas logo antes do prompt posicional, consomem o prompt como item da lista. Além disso, no Windows/PowerShell 5.1, passar string vazia `""` via shell pode ser removido. No adaptador Go (`exec.Command` / `DefaultNativeLauncher`), passar o prompt em `stdin` no modo `-p` ou separar argumentos com `--` antes do prompt posicional no modo interativo; evitar `--tools ""`.
2. **`stdin` aberto no modo `-p`**: sem fechar `stdin` (ou sem passar dados por ele), o `claude -p` espera 3 segundos imprimindo `Warning: no stdin data received in 3s, proceeding without it`. Fechar `stdin` (ou enviar o prompt via `stdin`) elimina a espera.
3. **Hooks `SessionStart` na inicialização**: plugins instalados do usuário (ex.: `superpowers`, hook Orca) executam em `SessionStart` antes do `system/init`, levando cerca de ~10–15 s no startup. Timeout de inicialização e parsers de `stream-json` devem tolerar eventos `system/hook_*` antes de `system/init`.
4. **Modo interativo (`claude` sem `-p`)**: ao abrir a TUI interativa no Windows Terminal (`DefaultNativeLauncher`), passar `--session-id <uuid>` (chat novo) ou `--resume <id>` (retomar), `--model`, `--effort`, `--permission-mode` e monitorar `~/.claude/projects/<encoded-cwd>/<sessionId>.jsonl` + `~/.claude/sessions/<pid>.json`, filtrando eventos anteriores ao início do turno atual.

## Ensaios reais do adaptador (T10)

### Matriz completa de T10

| Ensaio | Maestra / Modo | Worker / Sessão | Modelo pedido → observado | Resultado | Uso / Observações |
| --- | --- | --- | --- | --- | --- |
| `Antigravity → Claude` (chat novo) | Antigravity (`e909b2e5…`) | `claude` (`--watch-native`, `--read-only`, `d3a6beac-1e16-48df-814a-bf15ce6dd01d`) | `sonnet` (`medium`) → `claude-sonnet-5-5` | **Passou** (`MYO_T10_CLAUDE_OK`, ~1m17s) | `inference_calls_during_wait: 0`; `total_tokens: 50908` (`cache_read: 22471`); wakeup automático no Antigravity. |
| Retomada de chat existente (`--worker-session`) | Antigravity (`e909b2e5…`) | Semente `--no-watch` (`eea26742-4dac-4c37-9698-826e26f082ad`, `MYO_SEED_CLAUDE_42`) → retomada `--watch-native` | `sonnet` (`medium`) → `claude-sonnet-5-5` | **Passou** (`MYO_RESUME_CLAUDE_OK MYO_SEED_CLAUDE_42`) | Mesma sessão preservada; `inference_calls_during_wait: 0`; `total_tokens: 54069`; ignorou turno anterior no `.jsonl`. |
| Trava de sessão aberta (R06/único dono) | Antigravity (`e909b2e5…`) | Mesma sessão `eea26742…` ainda aberta em outra janela | `sonnet` → `unknown` | **Passou** (`ok: false`, exit 1 em <1 s) | Recusado antes de abrir janela ou chamar modelo: `"a sessão Claude ... já está aberta em outra janela ou processo"`. |
| `Codex → Claude` (chat novo) | `codex exec` (`gpt-6.1-sol`, `low`, `01a27662-8d1a-7353-8100-0963c4401c59`) | `claude` (`--watch-native`, `--read-only`, `c33b45c0-6b61-4b39-a623-7700036304b3`) | `sonnet` (`medium`) → `claude-sonnet-5-5` | **Passou** (`MYO_T10_CODEX_TO_CLAUDE_OK`, ~66 s no `delegate`) | `inference_calls_during_wait: 0`; `total_tokens: 53255`; validou fallback WMI do `wt.exe` quando o alias MSIX sai com 0 sem abrir aba em 15 s. |
| `Claude (maestra) → Antigravity` (chat novo) | `claude -p` (`sonnet`, `low`, `bb58f4e3-45c9-49d9-b944-f068490622fb`) | `agy -i` (`--watch-native`, `--read-only`, `a169ba97-67a2-46cb-b01f-531dde92bbc8`) | `gemini-4-hydrogen-medium` → `gemini-4-hydrogen-medium` | **Passou** (`MYO_T10_CLAUDE_TO_AGY_OK`, ~1m43s total) | `inference_calls_during_wait: 0`; `total_tokens: 18539`; validou default `gemini-4-hydrogen-medium` e probe Go puro do `transcript.jsonl`. |

## Melhorias aplicadas durante a validação (14/12/2026)

1. **Normalização de `--workspace` relativo (`cmd/simple-orchestrator/main.go`)**: converte caminhos relativos com `filepath.Abs` antes de passar `-d` ao Windows Terminal e ao wrapper PowerShell.
2. **Timeout e fallback WMI do Windows Terminal (`internal/providers/codex/native_windows.go`)**: `wtPIDTimeout` elevado de 20 s para 120 s (pico observado de 84 s em abertura carregada); se `wt.exe` sair com código 0 sem gravar o arquivo de PID em 15 s (comportamento observado dentro de `codex exec`), aciona fallback `Win32_Process.Create` via WMI antes de aguardar o PID.
3. **Probe Go puro para Antigravity (`internal/providers/antigravity/native.go`)**: leitura de `transcript_full.jsonl` / `transcript.jsonl` movida de `python -c` por tick para Go puro, restringindo `python` apenas à consulta ao `conversation_summaries.db` quando há candidato final/erro ou a cada 5 s.
