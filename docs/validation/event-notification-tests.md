# Testes de notificação orientada a eventos e retorno da delegação

Data: 14/12/2026  
Ambiente observado:
- `codex-cli 0.177.1`
- `agy 1.5.30`
- `claude 2.1.346 (Claude Code)`
- `simple-orchestrator` recompilado e instalado via `.\install.ps1` em `%LOCALAPPDATA%\Programs\simple-orchestrator\simple-orchestrator.exe` (testes C antes da reinstalação, D após a reinstalação)

## Resumo dos resultados

| Teste | Alvo | Resultado | Evidência / Diagnóstico |
| --- | --- | --- | --- |
| **A** | Toast do Windows (`showNotification` via PowerShell WinRT) | **Passou no sistema** (`TOAST_SENT_OK`, exit 0) | Registro sem bloqueio (`ToastEnabled` padrão; AppID PowerShell com `PeriodicNotificationCount: 66`). Exibição visual depende das configurações de Foco/Não Perturbe do Windows do usuário. |
| **B** | Codex `app-server` / `codex queue` (`codex-cli 0.177.1`) | **Indisponível no Codex Desktop** | `codex app-server daemon version` falha com `os error 10061` (conexão recusada em `~/.codex/app-server-control/app-server-control.sock`, sem atualização desde 23/10/2026). Sem canal externo para enfileirar resultado de volta em sessão aberta do Codex Desktop. |
| **C** | Antigravity como maestra sem `--detach` (`evt-test-agy-wake-02`) | **Passou (wakeup automático)** | `delegate` para Codex (`gpt-6.1-sol`, `low`, `--watch-native`, sem `--detach`) rodou em segundo plano (~2 min) e acordou o chat automaticamente ao concluir com `ok: true`, `summary: "MYO_WAKE_AGY_OK"`, `observed_model: "gpt-6.1-sol"`, `inference_calls_during_wait: 0`, `usage.total_tokens: 22672`. |
| **D** | Fluxo `--detach` + `collect` (`evt-test-detach-01`, `--no-watch`) | **Passou (coleta manual)** | `delegate --detach --no-watch` retornou imediato `exit 0` (`status: "dispatched"`, método `wmi`, `pid: 3588`); `collect` imediato retornou `exit 3` (`status: "running"`); `collect` após término retornou `exit 0` com `summary: "MYO_DETACH_TEST_OK"`, `observed_model: "unknown"`, `inference_calls_during_wait: 0`, `usage.total_tokens: 23621`, gerando `.result.json` e `.summary.md`. |

## Conclusão operacional sobre retorno por eventos

1. **Antigravity como maestra**: funciona de forma orientada a eventos quando executa `delegate` **sem `--detach`** e encerra o turno assim que o comando vai para segundo plano.
2. **Codex Desktop como maestra**: continua sem wakeup automático no chat porque o socket `app-server-control.sock` recusa conexão (`os error 10061`). O fluxo suportado segue sendo `--detach` + toast do Windows (`--notify=true`) + pedido do usuário para rodar `collect`.
3. **Observação adicional**: no Teste D (`--no-watch`, `codex exec --json`), `observed_model` veio como `"unknown"`, enquanto no Teste C (`--watch-native`, TUI via arquivo de sessão) `observed_model` veio preenchido como `"gpt-6.1-sol"`.

## Modelos padrão atualizados nesta rodada

- **Codex**: `gpt-6.1-sol`, esforço `low` (com apelidos adicionados em `internal/protocol` para `gpt-6.3-astra`, `gpt-6.2-sol`, `gpt-6.2-astra` e `gpt-6.1-terra`).
- **Antigravity**: `gemini-4-hydrogen-medium`, esforço `medium`.
- **Claude**: `sonnet`, esforço `medium` (aprovado para implementação da T10).
