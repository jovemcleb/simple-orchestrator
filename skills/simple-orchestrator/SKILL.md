---
name: simple-orchestrator
description: Delegar tarefas entre Codex, Antigravity e Claude Code na mesma máquina usando a ponte local simple-orchestrator. Use quando o usuário pedir para delegar, passar uma tarefa, pedir uma revisão ou análise a outro agente local (Codex, Antigravity ou Claude) e receber o resultado de volta neste chat.
---

# Simple Orchestrator (Codex ⇄ Antigravity ⇄ Claude)

Use esta skill quando o usuário pedir para **delegar uma tarefa a outro agente local** (Codex, Antigravity ou Claude) e receber o resultado de volta neste mesmo chat, pela ponte `simple-orchestrator`.

Binário instalado por padrão em:

```powershell
"$env:LOCALAPPDATA\Programs\simple-orchestrator\simple-orchestrator.exe"
```

## 1. Montar um plano curto

1. Se o objetivo, o escopo, os limites de escrita ou o critério de aceite não estiverem claros, pergunte ao usuário, **uma pergunta por vez**, antes de delegar. Se a skill `grill-me` estiver disponível, use-a.
2. Defina:
   - `--target`: arquivo, pasta ou escopo.
   - `--change`: o que o worker deve fazer.
   - `--constraints`: limites (por padrão, **somente leitura**; só autorize escrita em arquivos específicos quando o usuário pedir).
   - `--acceptance`: como saber que deu certo (algo observável).
   - Worker (`codex`, `antigravity` ou `claude`) e, se o usuário pedir, modelo e esforço.
3. Nunca acesse banco de dados de negócio real nem faça push/deploy sem autorização explícita.

## 2. Identificar a sessão atual (nunca use "latest")

- **Codex**: use o valor real de `$env:CODEX_THREAD_ID`.
- **Antigravity**: use o `Conversation ID` informado em `<user_information>`.
- **Claude Code**: use o `sessionId` da sessão atual (visível em `~/.claude/sessions/<pid>.json` ou na variável/contexto da sessão, nunca `latest`).
- Nunca passe `latest`, `last` ou `ultima` como ID: a ponte rejeita sessões ambíguas.

Modelos padrão (quando o usuário não escolher):

| Worker | Padrão | Observação |
| --- | --- | --- |
| Antigravity | `gemini-helium-medium`, esforço `medium` | Modelos diretos: `helium`, `neon` e `hydrogen` (`low`, `medium`, `high`, `xhigh`) e `carbon` (`low`, `medium`, `high`). Modelos compostos (planner + executor): `orchestrator neon` e `orchestrator carbon`, com `--effort low`, `medium` ou `high` (sem `--effort`: `high`). O esforço vale para os dois papéis: Neon ou Carbon planeja e Helium executa. A ponte recusa níveis que o modelo não oferece. O `orchestrator argon` só funciona se o plano o oferecer e não aceita esforço. O `gemini-3.8-flash` só é usado se pedido explicitamente. Se o modelo ou o esforço observado divergir do pedido, a tarefa falha com o motivo (R04). |
| Codex | `gpt-6.1-sol`, esforço `low` | Aceita `--model` (`gpt-6.1-sol`, `gpt-6.2-sol`, `gpt-6.2-astra`, `gpt-6.3-astra`, `gpt-6.1-terra`) e `--effort` explícitos. |
| Claude | `sonnet`, esforço `medium` | Aceita `--model` (`sonnet`, `opus`, `fable` ou nome completo) e `--effort` (`low`, `medium`, `high`, `xhigh`, `max`). Rejeita falhas silenciosas e troca de modelo (R04). |

Chat do worker:
- **Continuar um chat existente**: passe `--worker-project "<projeto>"` e `--worker-chat "<nome do chat>"`, ou `--worker-session "<ID>"`. O chat **não pode estar aberto em outro lugar**: no Codex, feche-o no Codex Desktop, no VS Code ou em outra janela do Codex (o Codex só permite um app por conversa); no Antigravity, feche outras janelas do `agy` e a conversa na IDE (duas instâncias sobrescrevem o histórico). A ponte recusa na hora quando detecta isso; explique ao usuário o que fechar.
- **Criar um chat novo** (padrão): omita esses campos e, se quiser, passe `--worker-chat-title "<título>"`. A ponte registra o chat no histórico do Codex ou do Antigravity. No Codex Desktop, o chat novo só aparece na barra lateral depois de recarregar o app.

Qual dos dois usar (se o usuário escolheu, siga a escolha dele):

- **Na dúvida, chat novo.** Contexto limpo mantém o worker focado, e abrir um chat custa pouco. O caro é reler arquivos: continuar só compensa quando evita isso.
- **Continue o mesmo chat** para corrigir ou completar o que o worker acabou de fazer, ou para outra pergunta sobre os mesmos arquivos logo em seguida. Use `--worker-session` com o `event.source_session_id` do resultado anterior e um `--task-id` ou `--attempt-id` novo. A janela da tarefa anterior ainda segura o chat: peça ao usuário para fechá-la antes.
- **Abra um chat novo** para outra tarefa ou módulo, para revisão independente (o worker não deve herdar as próprias conclusões), quando o chat ficou longo ou seguiu um caminho errado, quando os arquivos mudaram muito desde então e sempre com `--worktree`. Se algo do chat anterior importar, resuma em poucas linhas no `--prompt`.

## 3. Delegar e aguardar o retorno

```powershell
& "$env:LOCALAPPDATA\Programs\simple-orchestrator\simple-orchestrator.exe" delegate `
  --run-key "<chave-unica-do-fluxo>" `
  --task-id "task-01" `
  --attempt-id "att-01" `
  --maestra-provider "codex" `
  --maestra-session "<ID-DA-SESSAO-ATUAL>" `
  --worker-provider "antigravity" `
  --workspace "<pasta do projeto>" `
  --target "<alvo>" `
  --change "<o que fazer>" `
  --constraints "Somente leitura; não alterar código" `
  --acceptance "<critério observável>" `
  --prompt "<instruções adicionais>" `
  --auto-ack
```

- Para o sentido inverso (Antigravity delegando ao Codex), troque `--maestra-provider "antigravity"` e `--worker-provider "codex"`.
- **Não passe `--timeout`** a menos que o usuário peça: a ponte espera o fim do primeiro turno do worker.
- O resultado volta como JSON no `stdout` (código de saída `0`): confira `ok`, `event.summary`, `event.observed_model` e `inference_calls_during_wait` (deve ser `0`). Se vier `"summary_truncated": true`, `event.summary` foi cortado em 16.000 bytes: leia no `summary_file` só o trecho que faltar para a tarefa, e avise o usuário se responder sem o texto completo. Em falha (código `1`), leia `event.summary` no `stdout`; erros de validação saem como JSON no `stderr`. Apresente o resultado ao usuário neste chat.

### Como esperar sem gastar inferência

- **Antigravity (sem `--detach`)**: rode `delegate` normalmente (sem `--detach`). Se o `run_command` passar o comando para segundo plano após 10s, **encerre o turno** sem consultar status nem rodar outros comandos; o Antigravity **acorda o chat automaticamente** com a saída assim que o worker terminar, sem o usuário precisar pedir `collect`.
- **Claude Code (sem `--detach`)**: rode `delegate` em segundo plano pela ferramenta Bash/PowerShell (`run_in_background`) **sem `--detach`** e encerre o turno; o Claude Code é avisado automaticamente quando o processo terminar.
- **Codex (padrão: `--detach`)**: enquanto um comando roda, o shell devolve o controle ao modelo a cada `yield_time_ms`, e **cada retorno é uma chamada completa ao modelo com todo o contexto do chat**. Por isso, delegue desacoplado:
  1. Acrescente `--detach` ao comando acima (com `--run-key`). Ele valida a tarefa, inicia a ponte em segundo plano e responde em segundos com `"status": "dispatched"`, `"summary_file"` e o comando `collect`.
  2. Diga ao usuário que o worker está trabalhando na janela dele. Com `"wakes_chat": true`, este chat recebe sozinho uma mensagem `[Simple Orchestrator]` quando o worker terminar, desde que a conversa continue aberta no Codex. Com `false`, uma notificação do Windows avisa o fim e o usuário deve pedir "pegue o resultado". Mostre o comando `collect`. **Encerre o turno**: não consulte o status, não espere, não rode outros comandos.
  3. Quando a mensagem `[Simple Orchestrator]` chegar ou o usuário pedir o resultado, rode uma única vez (se já apresentou esse resultado, não rode de novo) o comando `collect` que veio na mensagem ou na resposta do `delegate`. Mantenha o `--state-dir`: no sandbox do Codex Desktop, `%LOCALAPPDATA%` aponta para outra pasta, e sem ele o resultado não é encontrado. Com ele, o `collect` funciona dentro do sandbox:
     ```powershell
     & "$env:LOCALAPPDATA\Programs\simple-orchestrator\simple-orchestrator.exe" collect --run-key "<chave>" --task-id "task-01" --attempt-id "att-01" --state-dir "<pasta que veio no comando>"
     ```
     Código `0`: o JSON é o mesmo do `delegate` síncrono (incluindo `summary_file`, um `.summary.md` em texto limpo). Se o terminal truncar o JSON, leia o `summary_file` com o leitor de arquivos. Código `1`: falha, leia `event.summary` ou `error`. Código `3`: o worker ainda está trabalhando; avise o usuário e encerre o turno de novo, sem repetir a consulta.
  4. Em tarefas encadeadas com `--depends-on`, passe `--wake=false` nas intermediárias cujo resultado o usuário não precisa ver: cada aviso é um turno do modelo.
- **Codex síncrono** (só se o usuário pedir para esperar no chat): rode sem `--detach`. Abra o comando com `yield_time_ms: 30000` e, enquanto ele roda, use apenas `write_stdin` vazio (`chars: ""`) com `yield_time_ms: 300000`. Entre uma consulta e outra, não escreva mensagens nem rode outros comandos.
- Nos dois casos do Codex, **execute o `delegate` fora do sandbox** (peça aprovação ou escalação): dentro do sandbox a ponte não consegue gravar o estado em `%LOCALAPPDATA%\SimpleOrchestrator` nem abrir a janela do worker (`Access is denied`).
- Se o chat atual já tiver muito contexto, sugira ao usuário delegar a partir de um chat novo e enxuto.

### Várias delegações ao mesmo tempo

- A ponte roda até 4 workers de cada provedor por vez; as demais esperam numa fila, sem gastar inferência e sem abrir janela. Se aparecer "Na fila" no `stderr`, avise o usuário e continue esperando como acima: **não** cancele nem repita a delegação.
- Use uma `--run-key` ou `--task-id` diferente para cada tarefa. Só passe `--max-parallel` se o usuário pedir outro limite.
- Não ponha dois workers para escrever nos mesmos arquivos ao mesmo tempo: a fila não protege os arquivos do projeto.
- **Workers que editam arquivos em paralelo**: passe `--worktree`. Cada um trabalha numa cópia git isolada, com as mudanças não commitadas do projeto, mas sem os arquivos ignorados (`node_modules`, `.env`). Não use em tarefas somente leitura nem junto com `--worker-session`, `--worker-chat` ou `--worker-project`.
  - As mudanças voltam em `event.worktree` (`changed`, `diff_stat`, `patch_file`, `path`, `branch`, `repo`); **elas ainda não estão no projeto**. Diga isso ao usuário, revise o patch e só aplique com `git -C "<repo>" apply "<patch_file>"` se o pedido dele incluir alterar o projeto. Se o `apply` recusar por conflito, explique; não force.
  - Se vier `event.worktree.error`, o trabalho está na pasta `path`. Não apague o worktree sem o usuário pedir.
- **Tarefa que precisa do resultado de outra**: use o mesmo `--run-key`, `--task-id` diferentes e `--depends-on "<task-id>"` (lista separada por vírgula). Dispare todas de uma vez; a ponte espera sem gastar inferência e põe os resultados no prompt da tarefa seguinte. Se uma dependência falhar, as seguintes falham sem rodar: repita com outro `--attempt-id`.

### Acompanhamento ao vivo (padrão)

- **Nunca passe `--no-watch` nem `--watch-native=false` por conta própria.** Por padrão, toda delegação DEVE abrir a janela com a **tela interativa da CLI do worker** (`codex`, `agy -i` ou `claude`), já com a tarefa como primeiro prompt, para o usuário acompanhar ao vivo.
- Só use `--no-watch` (segundo plano sem nenhuma janela) ou `--watch-native=false` (worker sem tela + janela de log somente leitura) quando o **usuário pedir explicitamente** para rodar em segundo plano ou sem abrir janela.
- A ponte devolve o resultado quando esse primeiro turno termina, e a janela continua aberta. O que o usuário digitar nela depois não entra no resultado.
- **Não feche a janela antes do fim do turno**: isso interrompe a tarefa e a ponte retorna falha com o motivo.
- Se a CLI do worker mostrar um diálogo (aviso de limite de uso, confirmação, login), a tarefa fica parada até o usuário responder na janela. Avise o usuário se a espera demorar.
- Nos dois modos sem tela, o worker Antigravity esvazia temporariamente os MCPs globais de `~/.gemini/config/mcp_config.json` e restaura os bytes exatos ao terminar (conferidos por SHA-256). Se a ponte for interrompida no meio, a próxima delegação ao Antigravity recupera a configuração a partir de `mcp_config.json.myo-backup`; não apague esse arquivo.
- Em todos os modos, o log legível fica em `%LOCALAPPDATA%\SimpleOrchestrator\live\<run_id>\<task_id>-<attempt_id>.live.log` e a cópia integral do resumo em `%LOCALAPPDATA%\SimpleOrchestrator\detached\<run_key_ou_id>__<task_id>__<attempt_id>.summary.md`.

## 4. Confirmar e encerrar

Com `--auto-ack`, o recebimento já fica confirmado. Sem ele, depois de validar o resultado contra o critério de aceite:

```powershell
$bin = "$env:LOCALAPPDATA\Programs\simple-orchestrator\simple-orchestrator.exe"
& $bin ack --run-id "<run_id>" --task-id "task-01" --attempt-id "att-01"
& $bin finish --run-id "<run_id>"
```

Para consultar ou recuperar uma execução interrompida:

```powershell
& $bin status --run-id "<run_id>" --recover
```

## Limites

- Nesta versão, os provedores suportados são **Codex**, **Antigravity** e **Claude Code**. O worker GitHub Copilot é experimental e fica desligado (`--experimental-copilot`).
- Os workers rodam sem pedir aprovação a cada comando (`--ask-for-approval never` no Codex, `--dangerously-skip-permissions` no Antigravity e `--permission-mode bypassPermissions` no Claude quando não for somente leitura). Com `--read-only`, o Codex usa `--sandbox read-only`, o Antigravity usa `--mode plan --sandbox` (sem `--dangerously-skip-permissions`) e o Claude usa `--permission-mode plan`. Use em projetos confiáveis e mantenha `--constraints` restritivo.
