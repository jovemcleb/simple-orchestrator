# Simple Orchestrator

![Simple Orchestrator: Codex, Antigravity e Claude Code ligados pela ponte. Agentes de IA trabalhando juntos.](docs/assets/banner.webp)

Delegue tarefas entre o **Codex**, o **Antigravity** e o **Claude Code** na sua máquina e acompanhe o outro agente trabalhando **ao vivo**, na tela da própria CLI. Quando ele termina, o resultado volta para o chat que pediu.

```text
Você, no chat do Codex:  "delegue ao Antigravity: revise o README e liste 3 melhorias"
        │
        ▼
 skill simple-orchestrator ──► simple-orchestrator delegate
                                   │
                                   ├─► abre uma janela com o `agy` já executando a tarefa (você assiste)
                                   │
                                   └─◄ fim do turno: o resultado volta como JSON para o chat do Codex
                                       (a janela continua aberta para você ler)
```

Funciona em todas as direções entre **Codex**, **Antigravity** e **Claude Code**.

> **Estado:** Windows validado em ensaios reais com Codex CLI 0.177, Antigravity CLI 1.6.3 e Claude Code 2.1.346. Suporte a **macOS e Linux** implementado (instalador `install.sh`, CI e pacotes de release), ainda pendente de validação real nas CLIs/UIs desses sistemas. Veja [Limitações](#limitações).

## Requisitos

| Requisito | Para quê | Como conferir |
| --- | --- | --- |
| Windows 10/11, macOS ou Linux | No Windows usa APIs nativas; no macOS usa `Terminal.app`/iTerm2 (`osascript`); no Linux usa o emulador de terminal disponível (ou `--no-watch` sem GUI). | — |
| [Node.js](https://nodejs.org/) (com npm) | O Codex CLI é instalado pelo npm. | `node --version` |
| [Codex CLI](https://github.com/openai/codex), logado | Worker e maestra Codex. Instale com `npm install -g @openai/codex` e faça `codex login`. | `codex --version` |
| Antigravity CLI (`agy`), logada | Worker e maestra Antigravity. Instale o [Google Antigravity](https://antigravity.google), faça login e, se `agy` não estiver no PATH, rode `& "$env:LOCALAPPDATA\agy\bin\agy.exe" install`. | `agy --version` |
| Claude Code CLI (`claude`), logada *(opcional)* | Worker e maestra Claude Code. Instale o Claude Code e faça login (`claude auth login`). | `claude --version` |
| Windows Terminal (opcional) | Abas em vez do console clássico. | `wt --version` |

Go 1.27+ só é necessário para compilar a partir do código.

## Instalação

**Opção 1: um comando** (baixa a última release):

```powershell
irm https://raw.githubusercontent.com/jovemcleb/simple-orchestrator/main/install.ps1 | iex
```

**Opção 2: pela release.** Baixe `simple-orchestrator-windows-amd64.zip` em [Releases](https://github.com/jovemcleb/simple-orchestrator/releases), extraia e rode `.\install.ps1`.

**Opção 3: pelo código** (requer Go 1.27+):

```powershell
git clone https://github.com/jovemcleb/simple-orchestrator
cd simple-orchestrator
.\install.ps1
```

**macOS e Linux** (um comando, baixa a última release):

```bash
curl -fsSL https://raw.githubusercontent.com/jovemcleb/simple-orchestrator/main/install.sh | bash
```

Ou, a partir de um clone ou pacote extraído, rode `./install.sh` (instala em `~/.local/bin` e copia a skill para os hosts existentes).

O instalador:
1. coloca `simple-orchestrator.exe` em `%LOCALAPPDATA%\Programs\simple-orchestrator` e adiciona essa pasta ao seu PATH;
2. copia a skill `simple-orchestrator` para as pastas de skills do Codex (`~/.codex/skills`, `~/.agents/skills`), do Antigravity (`~/.gemini/antigravity/skills`, `~/.gemini/skills`) e do Claude Code (`~/.claude/skills`) que existirem, guardando cópias antigas em `...\simple-orchestrator\backups`;
3. confere os pré-requisitos e avisa o que falta (os avisos não interrompem a instalação).

Depois, **reinicie o Codex, o Antigravity e o Claude Code** para eles carregarem a skill.

### Conferir a instalação

Num terminal **novo** (para o PATH atualizado valer):

```powershell
simple-orchestrator version   # deve mostrar a versão, ex.: simple-orchestrator v0.6.0
codex --version
agy --version
```

Se tudo responder, faça o primeiro uso abaixo com uma tarefa pequena. Se o worker responder e o resultado voltar ao chat, está funcionando.

## Primeiro uso

No chat do **Codex** (Desktop, extensão do VS Code ou CLI):

> Use a skill simple-orchestrator e delegue ao Antigravity: leia o README.md e liste 3 melhorias. Somente leitura.

No chat do **Antigravity**:

> Use a skill simple-orchestrator e delegue ao Codex: revise `src/app.ts` e aponte possíveis bugs. Somente leitura.

No chat do **Claude Code**:

> Use a skill simple-orchestrator e delegue ao Antigravity: revise `README.md` e liste 3 melhorias. Somente leitura.

O que acontece:
1. O agente monta a tarefa (alvo, objetivo, limites e critério de aceite) e chama `simple-orchestrator delegate`, informando o ID da conversa atual (a skill ensina onde achá-lo).
2. **No Codex, aprove a execução fora do sandbox** quando ele pedir. Dentro do sandbox a ponte não consegue gravar seu estado nem abrir a janela.
3. Abre uma janela com a tela interativa do outro agente, já trabalhando na tarefa.
4. Quando o primeiro turno dele termina, o comando devolve um JSON com o resultado, e o agente que pediu o lê e responde no seu chat. A janela continua aberta; o que você digitar nela depois não entra no resultado.

### Chat novo ou chat existente

Você decide no pedido:
- **Chat novo** (padrão): não diga nada, ou dê um título ("…num chat chamado 'Revisão da API'"). O chat é registrado no histórico do worker.
- **Continuar um chat existente**: diga o projeto e o nome do chat, ou o ID da conversa. Exemplo: *"delegue ao Antigravity, no chat 'Revisão da API' do projeto loja, …"*. A ponte acha a conversa e continua nela, com o contexto anterior.

Para continuar, **o chat não pode estar aberto em outro lugar**:
- **Codex:** o Codex só deixa um app usar cada conversa. Se ela estiver aberta no Codex Desktop, na extensão do VS Code ou em outra janela do Codex, a ponte recusa na hora e pede para fechar lá.
- **Antigravity:** o `agy` não impede duas janelas na mesma conversa, mas elas sobrescrevem o histórico uma da outra. A ponte recusa se houver outro `agy` aberto naquela conversa. Ela **não** detecta a conversa aberta na IDE do Antigravity; feche-a lá antes.

### Chamando direto do terminal

```powershell
simple-orchestrator delegate `
  --run-key "teste-1" --maestra-provider codex --maestra-session "teste-manual" `
  --worker-provider antigravity --workspace "C:\caminho\do\projeto" `
  --target "README.md" --change "Listar 3 melhorias" `
  --constraints "Somente leitura" --acceptance "Lista com 3 itens" --auto-ack
```

`--maestra-session` identifica quem recebe o resultado. Dentro do Codex é o `$env:CODEX_THREAD_ID`; no Antigravity, o Conversation ID da conversa. Numa chamada manual, use qualquer identificador seu (por exemplo, `teste-manual`), exceto `latest`, `last` ou `ultima`. Nesse caso o resultado fica só no terminal.

**Saída e códigos de retorno:**
- `0`: sucesso. O JSON do resultado sai no `stdout`.
- `1`: falha. Se o worker chegou a rodar, o JSON do evento (com `event.summary` explicando o motivo) sai no `stdout`; erros antes disso (argumentos inválidos, estado inacessível) saem como JSON no `stderr`.
- `2`: uso incorreto das opções.

Capture `stdout` e `stderr`.

## Acompanhamento ao vivo

| Modo | Como ativar | O que você vê |
| --- | --- | --- |
| **Tela interativa** (padrão) | nada | A CLI do worker (`codex`, `agy -i` ou `claude`) numa janela, com a tarefa como primeiro prompt. **Não feche antes do fim do turno**: isso interrompe a tarefa. Se a CLI mostrar um diálogo (por exemplo, aviso de limite de uso ou confirmação), responda na janela; enquanto isso a tarefa fica parada. |
| Log traduzido | `--watch-native=false` | Worker sem tela e uma janela somente leitura com os eventos em texto. Fechar essa janela não afeta a tarefa. |
| Sem janela | `--no-watch` | Worker sem tela e nada abre; use quando ninguém for acompanhar. |

Em todos os modos, o log legível fica em `<estado>/live/<run_id>/<task_id>-<attempt_id>.live.log`, onde `<estado>` é `%LOCALAPPDATA%\SimpleOrchestrator` (Windows), `~/Library/Application Support/SimpleOrchestrator` (macOS) ou `~/.config/SimpleOrchestrator` (Linux).

## Comandos

| Comando | Para que serve |
| --- | --- |
| `delegate` | Inicia (ou reaproveita) uma execução, roda o worker e devolve o resultado em JSON. Com `--detach`, roda em segundo plano e responde na hora. |
| `collect --run-key <k> --task-id <t> --attempt-id <a> [--summary-only]` | Lê o resultado de um `delegate --detach`. Código `3` enquanto o worker ainda trabalha. Com `--summary-only`, imprime só o texto final limpo e completo, sem o corte de 16.000 bytes. |
| `status --run-id <id> [--recover]` | Mostra o estado salvo de uma execução e recupera após interrupção. Se você só tem o `--run-key`, o `run_id` correspondente está em `%LOCALAPPDATA%\SimpleOrchestrator\run_keys.json`. |
| `ack --run-id <id> --task-id <t> --attempt-id <a>` | Confirma que a maestra processou o resultado (ou use `--auto-ack` no `delegate`). |
| `finish --run-id <id>` | Encerra a execução depois que todas as entregas foram confirmadas. |
| `update [--check]` | Verifica ou instala a última release do GitHub (`--check` só consulta). Em builds de release, o CLI também verifica em cache a cada 24 h e avisa no `stderr` quando há versão nova (desative com `SIMPLE_ORCHESTRATOR_NO_UPDATE_CHECK=1`). |
| `version` | Mostra a versão. |

Principais opções do `delegate` (veja todas com `simple-orchestrator delegate -h`):

| Opção | Descrição |
| --- | --- |
| `--maestra-provider`, `--maestra-session` | Quem pediu (`codex`, `antigravity` ou `claude`) e o ID real da sessão que recebe o resultado. |
| `--worker-provider` | Quem executa: `codex`, `antigravity` ou `claude`. |
| `--workspace` | Pasta do projeto onde o worker trabalha. |
| `--target`, `--change`, `--constraints`, `--acceptance`, `--prompt` | A tarefa: alvo, objetivo, limites, critério de aceite e instruções extras. |
| `--model`, `--effort` | Modelo e esforço do worker. Padrões: Codex `gpt-6.1-sol`/`low`; Antigravity `gemini-helium-medium`/`medium`; Claude `sonnet`/`medium`. No Antigravity, `"orchestrator neon"` e `"orchestrator carbon"` aceitam `low`, `medium` ou `high` (padrão `high`), aplicado ao planner e ao executor (Helium). |
| `--read-only` | Ativa modo somente leitura no worker (Codex: `--sandbox read-only`; Antigravity: `--mode plan --sandbox`; Claude: `--permission-mode plan`). |
| `--worker-session` ou `--worker-project` + `--worker-chat` | Continua um chat existente do worker em vez de criar um novo. |
| `--worker-chat-title` | Título do chat novo. |
| `--timeout` | Limite em segundos (padrão: sem limite; espera o fim do turno). |
| `--auto-ack` | Confirma o recebimento automaticamente. |
| `--max-parallel` | Quantos workers de cada provedor podem rodar ao mesmo tempo (padrão: `4`; `0` = sem limite). Aceita um número ou uma lista, como `codex=2,antigravity=4`. |
| `--worktree` | Roda o worker numa cópia isolada do projeto e devolve as mudanças como patch. Veja [Cópia isolada](#cópia-isolada---worktree). |
| `--depends-on` | Tarefas da mesma execução que precisam terminar com sucesso antes desta, separadas por vírgula. Veja [Tarefas em sequência](#tarefas-em-sequência---depends-on). |
| `--detach` | Roda a delegação num processo oculto em segundo plano e devolve na hora o comando `collect`. Quando o worker termina, aparece uma notificação do Windows e, se quem delegou foi o Codex, o chat é avisado. Exige `--run-key` ou `--run-id`. |
| `--wake=false` | Com `--detach`, não avisa o chat do Codex no fim. Útil quando só outra tarefa (`--depends-on`) precisa do resultado. |

O JSON de resposta traz `ok`, `event.summary` (a resposta do worker), `event.observed_model`, `event.usage` e `inference_calls_during_wait`, que deve ser sempre `0`: a ponte espera sem chamar nenhum modelo.

`event.usage` conta só o turno delegado, também quando o worker continua um chat existente; nesse caso o JSON traz `event.resumed: true`. Se a CLI não registrar o uso, o campo não aparece. Os provedores contam o cache de formas diferentes (no Codex e no Claude ele já está dentro de `input_tokens`; no Antigravity vem à parte), então compare tarefas do mesmo provedor.

Para não encher o contexto do chat, `event.summary` vai até 16.000 bytes. Acima disso ele é cortado, com um aviso no fim, e o JSON traz `summary_truncated: true` e `summary_bytes` (tamanho original). O texto completo fica sempre em `summary_file`.

### Várias delegações ao mesmo tempo

Até 4 workers de cada provedor rodam juntos. As delegações seguintes esperam numa fila, por ordem de chegada, sem chamar nenhum modelo e sem abrir janela até haver vaga. A ponte avisa que a tarefa está na fila pelo `stderr` ou, com `--detach`, por uma notificação. O `--timeout` só começa a contar quando o worker inicia.

Mude o limite numa delegação com `--max-parallel`, ou em todas com a variável `SIMPLE_ORCHESTRATOR_MAX_PARALLEL` (mesmo formato). A vaga é liberada quando o turno do worker termina ou se a ponte cair; a janela que continua aberta depois não ocupa vaga.

Se um worker delegar a outro do mesmo provedor, os dois ocupam vaga. Com limite baixo, as tarefas de cima podem ocupar todas as vagas e esperar para sempre pelas de baixo: nesse caso, aumente o limite ou use `0`.

### Cópia isolada (`--worktree`)

Com `--worktree`, o worker trabalha num [git worktree](https://git-scm.com/docs/git-worktree) próprio, em `<estado>/worktrees/`, e a sua pasta não é alterada. Assim, vários workers podem editar os mesmos arquivos ao mesmo tempo. A cópia parte do estado atual do projeto, com as mudanças ainda não commitadas e os arquivos novos. **Arquivos ignorados pelo git não vão junto**: `node_modules`, `.env` e afins precisam ser recriados na cópia, se a tarefa depender deles.

O resultado vem em `event.worktree`: `path`, `branch`, `changed`, `diff_stat` e `patch_file`. Se algo impedir a coleta das mudanças, `error` diz o motivo, e o trabalho continua na pasta `path`. Para trazer as mudanças para o projeto:

```powershell
git -C "<repo>" apply "<patch_file>"
```

O `git apply` aplica tudo ou nada: se o projeto mudou nas mesmas linhas ou em linhas vizinhas, ele recusa sem alterar arquivos. Isso vale também entre os patches de dois workers. Depois de aproveitar o resultado e fechar a janela do worker, remova a cópia:

```powershell
git -C "<repo>" worktree remove --force "<path>"
```

```powershell
git -C "<repo>" branch -D "<branch>"
```

A ponte só apaga sozinha uma cópia sem mudanças, e apenas nos modos sem tela; com a janela aberta, a pasta ainda está em uso. O projeto precisa ser um repositório git com pelo menos um commit. Na primeira vez num projeto, a CLI do worker pode perguntar na janela se você confia na pasta; a tarefa espera a resposta. `--worktree` sempre cria um chat novo; para continuar esse chat depois, passe a pasta do worktree em `--workspace`, sem `--worktree`.

### Tarefas em sequência (`--depends-on`)

`--depends-on "analise,testes"` faz a tarefa esperar as tarefas `analise` e `testes` da mesma execução (mesmo `--run-key`). Você pode disparar todas de uma vez: a espera não chama nenhum modelo, não abre janela e não ocupa vaga na fila. Quando elas terminam com sucesso, os resultados entram no prompt da nova tarefa, até 16.000 bytes somados, com o caminho do texto completo se algum for cortado.

- Se uma dependência falhar, a tarefa falha sem rodar, e as que dependem dela também. Depois de corrigir, delegue de novo com outro `--attempt-id`.
- Se a dependência não estiver em andamento nem tiver resultado em 30 s, a ponte recusa a tarefa; isso costuma ser um `--task-id` errado.
- As mudanças feitas em `--worktree` por uma dependência **não** aparecem na pasta da tarefa seguinte. Ela recebe os caminhos do worktree e do patch.

### Delegar sem esperar (`--detach`)

Enquanto um `delegate` comum roda, o chat do Codex precisa voltar ao modelo de tempos em tempos para continuar esperando, e cada retorno é uma chamada com todo o contexto do chat. Com `--detach`, o chat encerra o turno na hora e não gasta nada enquanto o worker trabalha:

1. `delegate --detach ...` valida a tarefa, inicia a ponte em segundo plano e devolve `{"status": "dispatched", "collect": "..."}`.
2. O worker trabalha normalmente (a janela ao vivo abre do mesmo jeito).
3. No fim do turno, a ponte grava o resultado em `%LOCALAPPDATA%\SimpleOrchestrator\detached\` mostra uma notificação do Windows e envia uma mensagem curta ao chat do Codex que delegou, com `codex queue`.
4. O chat começa um turno sozinho, em geral em menos de 30 s, e o agente roda o `collect`, que devolve o mesmo JSON do `delegate` síncrono.

- **A conversa precisa estar aberta no Codex.** Se estiver fechada, a mensagem deve ficar guardada até você abri-la. Se o chat estiver ocupado, ela espera o turno atual acabar.
- **A mensagem aparece como se fosse sua** e leva só o nome da tarefa e o comando `collect`, nunca o texto do worker. Cada aviso é um turno do modelo.
- **Sem aviso automático**, peça no chat "pegue o resultado". Isso vale para versões do Codex sem `codex queue`, para `--maestra-session` que não seja o ID real da conversa e para `--wake=false`. O campo `wakes_chat` da resposta diz se a ponte vai tentar avisar; a notificação final diz se conseguiu.
- No Antigravity e no Claude Code nada disso é necessário: eles já acordam o chat quando um comando em segundo plano termina.

## O que a ponte faz na sua máquina

É importante saber antes de usar:

- **Workers sem confirmação por comando.** O Codex roda com `--ask-for-approval never`, o Antigravity com `--dangerously-skip-permissions` (ou `--mode plan --sandbox` com `--read-only`) e o Claude com `--permission-mode bypassPermissions` (ou `plan` com `--read-only`). Use em projetos confiáveis e peça limites claros (por exemplo, "somente leitura").
- **Históricos dos apps.** Para o chat delegado aparecer no Codex e no Antigravity, a ponte atualiza os arquivos locais deles (`~/.codex/state_5.sqlite` e `session_index.jsonl`; `~/.gemini/antigravity*/conversation_summaries.db`). Esses formatos não são públicos e podem mudar em atualizações dos apps.
- **MCPs do Antigravity (só nos modos sem tela: `--watch-native=false` ou `--no-watch`).** Para o `agy` sem tela não travar, a ponte esvazia temporariamente `mcpServers` em `~/.gemini/config/mcp_config.json` e restaura os bytes originais no fim, conferindo o SHA-256. Durante essa janela, novos `agy` iniciam sem MCPs. A configuração original fica guardada ao lado, em `mcp_config.json.myo-backup`; se a ponte for interrompida no meio, a próxima delegação ao Antigravity a recupera sozinha.
- **Janelas.** No Windows, com o Windows Terminal instalado, o worker abre numa janela nova com o perfil **Windows PowerShell** e um título fixo (`Simple Orchestrator · agy`, `· codex` ou `· claude`). Para voltar ao console clássico, defina `SIMPLE_ORCHESTRATOR_CONSOLE=classic`. Sem o Windows Terminal, a ponte tenta criar a janela fora do grupo de processos de quem chamou (direto ou via WMI), para ela continuar aberta depois que o comando termina. Se o Windows não permitir nenhum dos dois, a janela abre mesmo assim, mas fecha quando o comando da maestra terminar. No **macOS**, abre no `Terminal.app` (ou iTerm2 com `SIMPLE_ORCHESTRATOR_TERMINAL=iterm2`). No **Linux**, detecta automaticamente o emulador instalado (`x-terminal-emulator`, `gnome-terminal`, `konsole`, `kitty`, `alacritty`, `wezterm`, `xfce4-terminal`, `xterm`) ou usa `SIMPLE_ORCHESTRATOR_TERMINAL`; sem GUI/SSH, use `--no-watch`.
- **Estado.** Diário, outbox e logs ficam em `%LOCALAPPDATA%\SimpleOrchestrator` (Windows), `~/Library/Application Support/SimpleOrchestrator` (macOS) ou `~/.config/SimpleOrchestrator` (Linux).

## Solução de problemas

| Sintoma | Causa e solução |
| --- | --- |
| `Access is denied` ao delegar a partir do Codex | O comando rodou dentro do sandbox. Aprove a execução fora do sandbox. |
| "o chat … do Codex está aberto em outro app" | A conversa que você quer continuar está aberta no Codex Desktop, no VS Code ou em outra janela do Codex. Feche-a lá, ou delegue para um chat novo. |
| "a conversa … do Antigravity já está aberta em outra janela do agy" | Feche a outra janela do `agy` nessa conversa, ou delegue para um chat novo. |
| A tarefa falhou com "janela fechada antes do turno terminar" | A janela do worker foi fechada no meio. Delegue de novo e deixe-a aberta até o resultado voltar. |
| A janela do worker está parada e nada acontece | Veja se a CLI mostra um diálogo (aviso de limite de uso, confirmação, login) e responda. |
| `codex` ou `agy` não encontrado | Instale a CLI e abra um terminal novo; confira com `codex --version` / `agy --version`. |
| O worker falha logo no início por autenticação | Faça login de novo na CLI (`codex login`, ou abra o `agy` e entre na conta). |
| O chat delegado não aparece no Codex Desktop | O Desktop mantém a lista em memória; recarregue ou reinicie o app. |
| `--model gemini-3.8-flash-high conflicts with --effort` | No `agy -p`, esse modelo só aceita `--effort high`. |
| A skill não aparece no host | Reinicie o app depois de instalar. Se o host usar outra pasta de skills, copie `skills/simple-orchestrator` para ela. |
| Quero ver o que aconteceu | Abra o log em `live/<run_id>/` dentro da pasta de estado (`%LOCALAPPDATA%\SimpleOrchestrator` no Windows, `~/Library/Application Support/SimpleOrchestrator` no macOS ou `~/.config/SimpleOrchestrator` no Linux). |

## Limitações

- Provedores suportados: **Codex ⇄ Antigravity ⇄ Claude Code**, no Windows (validado em ensaios reais), macOS e Linux (em validação real).
- A ponte devolve o resultado do **primeiro turno** do worker; perguntas do worker com ida e volta e vários workers em paralelo ainda não existem.
- O título dado ao chat delegado ainda não é aplicado no índice da IDE do Antigravity.
- **GitHub Copilot (experimental):** existe um adaptador (`--experimental-copilot`, com `--model` e `--effort` obrigatórios), mas ele só funciona se a CLI do Copilot estiver logada numa conta que libere modelos explícitos. Se a CLI trocar o modelo pedido por outro, a ponte falha em vez de aceitar a troca.

## Desinstalar

```powershell
& ([scriptblock]::Create((irm https://raw.githubusercontent.com/jovemcleb/simple-orchestrator/main/install.ps1))) -Uninstall
```

Ou, numa pasta com o `install.ps1`: `.\install.ps1 -Uninstall`. Adicione `-Purge` para apagar também o estado em `%LOCALAPPDATA%\SimpleOrchestrator`.

No **macOS e Linux**: `./install.sh --uninstall` (adicione `--purge` para apagar também o estado salvo).

## Contribuir

Quer adicionar o OpenCode ou outra CLI? Leia o [CONTRIBUTING.md](CONTRIBUTING.md), que explica como criar um provedor seguindo o mesmo padrão. O planejamento e as decisões estão em [.specs/](.specs/), e as validações reais em [docs/validation/](docs/validation/).

## Licença

[MIT](LICENSE). As skills de terceiros em `.agents/skills/` mantêm as licenças originais (veja os arquivos `LICENSE` de cada uma).

Projeto independente, sem vínculo com a OpenAI, o Google ou a Anthropic. Codex, Antigravity, Claude Code e seus logotipos pertencem às respectivas empresas.
