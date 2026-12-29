# T09 — Validação real do primeiro par (Codex ⇄ Antigravity)

Data: 23/10/2026. Escopo: uma maestra, um worker, uma tarefa sem dados de negócio, sem escrita em produto, retorno síncrono no `stdout` da ponte. Todos os workers rodaram com o padrão atual `--watch-native` (tela interativa da CLI do worker em janela própria).

## Resultado

| Direção | Host da maestra | Worker | Resultado | Retorno à maestra | Inferências na espera |
| --- | --- | --- | --- | --- | --- |
| Codex → AGY | `codex exec` (`gpt-6.1-sol`, low) | `agy -i` (`gemini-3.8-flash-high`) | `MYO_T09_AGY_OK` | `destination_session_id` = sessão da maestra Codex | 0 |
| AGY → Codex | `agy -p` (`gemini-3.8-flash-high`, high) | `codex` TUI (`gpt-6.1-sol`, low, read-only) | `MYO_T09_CODEX_OK` | `destination_session_id` = conversa da maestra AGY | 0 |

Nas duas direções a janela interativa do worker abriu sozinha, a ponte devolveu o JSON ao fim do primeiro turno e a janela continuou aberta depois do fim do comando da maestra.

Ensaios de apoio na mesma data, chamando a ponte direto do terminal: Codex TUI `MYO_TUI_OK` (44 s), AGY `agy -i` `MYO_AGY_TUI_OK` (16 s).

## Achados e correções

1. **Sandbox do Codex bloqueia a ponte.** Rodando no sandbox padrão, o `delegate` falhou com `mkdir %LOCALAPPDATA%\SimpleOrchestrator\runs\...: Access is denied`. A ponte precisa gravar estado fora do workspace, abrir janelas e escrever nos históricos das UIs. Com o comando executado fora do sandbox (equivalente a aprovar a escalação no Codex Desktop), passou. A skill passou a instruir o pedido de escalação para o `delegate`.
2. **Antigravity encerra a janela do worker junto com o comando.** O `run_command` do AGY roda comandos num job do Windows que nega `CREATE_BREAKAWAY_FROM_JOB` (`Access is denied`, confirmado com um executável de diagnóstico); a janela do Codex morria quando o comando da maestra terminava. Correção: quando o breakaway é negado, a ponte cria a janela via WMI (`Win32_Process.Create`), fora do job de quem chamou, com um wrapper PowerShell que repassa os argumentos já escapados (`ProcessStartInfo.Arguments`) e define `CI=true`. Reensaio: a janela do Codex permaneceu viva após o fim do `agy -p`.
3. **TUI exige console real.** `os/exec` sempre redireciona o stdin para `NUL`, e o Codex TUI recusa (`stdin is not a terminal`). A janela é criada com `CreateProcess` direto, sem redirecionar handles.
4. **`agy` em modo `-p`:** `--mode auto` não está disponível para esta conta (segue no modo padrão, com aviso), e `--model gemini-3.8-flash-high` exige `--effort high` (o modo interativo aceitou `--effort low`).
5. **Fim de turno no AGY interativo:** não há evento explícito. A ponte exige, ao mesmo tempo, `CASCADE_RUN_STATUS_IDLE` e `not_fully_idle = 0` em `conversation_summaries.db` e uma resposta final do modelo (sem tool calls) no `transcript.jsonl` depois do prompt delegado. Observado: `RUNNING/1` → `IDLE/0` em ~3 s após a resposta.

## Tempo e consumo

- Worker Codex: ~34 s por turno simples; ~26 mil tokens de entrada (contexto padrão do Codex), metade em cache.
- Worker AGY: ~7–16 s; ~9 mil tokens de entrada.
- Maestra AGY headless (`agy -p`): ~3 min até disparar o `delegate` e ~30 s para retomar após o fim do worker; o custo está na inicialização/planejamento da maestra, não na ponte.
- Modelo observado no AGY interativo: `unknown` (o transcript não registra o modelo).

## Continuar um chat existente (23/10/2026)

| Teste | Resultado |
| --- | --- |
| Codex como worker, continuando o chat "T09 AGY para Codex 2" pelo nome (`--worker-chat`) | Passou em 16 s: mesma sessão `01a169f8…`; a resposta citou o token do turno anterior (`MYO_RESUME_CODEX_OK MYO_T09_CODEX_OK`). |
| Antigravity como worker, continuando a conversa `6fdc67c3…` pelo ID (`--worker-session`) | Passou em 19 s: mesma conversa; a resposta citou o token anterior (`MYO_RESUME_AGY_OK MYO_T09_AGY_OK`). |
| Codex: continuar uma conversa aberta em outro app | Primeira tentativa travou até o timeout: a TUI mostrava "This conversation is open in another app". O Codex mantém uma trava de sistema em `~/.codex/thread-writer-locks/<id>.lock` enquanto a conversa está aberta (o Codex Desktop e o VS Code seguravam 15 de 16 conversas). Corrigido: a ponte detecta a trava e recusa em 0,5 s com instrução. |
| Antigravity: continuar uma conversa aberta em outra janela do `agy` | O `agy` só avisa ("Conversation already open … may cause conflicts") e as duas instâncias regravaram o `transcript.jsonl` (sumiram passos anteriores). Corrigido: a ponte recusa se outro `agy` estiver aberto na conversa (3,3 s, sem chamar modelo). Conversas abertas na IDE do Antigravity não são detectadas. |
| Antigravity: passo de sistema antes da resposta | A ponte encerrou cedo, com "sem resposta final", porque o índice ainda dizia ocioso. Corrigido: um passo que não é do modelo não encerra o turno, e "sem resposta final" só vale se persistir por 30 s. |

Achado adicional: a TUI do Codex pode abrir diálogos (por exemplo, "Approaching rate limits — switch model?") que esperam o usuário; se isso ocorrer durante o turno delegado, a tarefa fica parada até alguém responder na janela.

## Tokens de um chat retomado (29/12/2026)

Binário do commit `28dbbbe`, Windows, janela interativa do Codex, `gpt-6.1-sol`, `low`, `--read-only`. A primeira tarefa criou o chat e a segunda continuou nele com `--worker-session`; a janela da primeira foi fechada antes.

| Tarefa | `resumed` | Entrada | Cache (já na entrada) | Saída | Total informado | Total no arquivo da sessão |
| --- | --- | --- | --- | --- | --- | --- |
| 1, chat novo | não | 46.765 | 35.728 | 55 | 46.820 | 46.820 |
| 2, mesmo chat | sim | 23.719 | 23.503 | 31 | 23.750 | 23.750 |

O contador do Codex no fim marcava 70.570, a soma dos dois turnos. A segunda resposta reaproveitou a informação da primeira. A última coluna vem da soma de `last_token_usage`, que a ponte não usa.

O mesmo par de tarefas no Antigravity (`gemini-helium-low`) e no Claude (`sonnet`, `low`, observado `claude-sonnet-5-6`), com a janela interativa. Os valores informados são iguais aos calculados à parte nos arquivos das sessões:

| Worker | Tarefa | `resumed` | Entrada | Cache | Saída |
| --- | --- | --- | --- | --- | --- |
| Antigravity | 1, chat novo | não | 22.178 | 17.153 | 216 |
| Antigravity | 2, mesmo chat | sim | 16.382 | 0 | 125 |
| Claude | 1, chat novo | não | 101.622 | 71.406 (já na entrada) | 312 |
| Claude | 2, mesmo chat | sim | 54.519 | 54.268 (já na entrada) | 44 |

Na primeira tarefa, o Claude gravou 3 linhas para 2 mensagens; cada mensagem foi contada uma vez.

## Limites e pendências

- As maestras foram as CLIs (`codex exec`, `agy -p`), não as UIs Codex Desktop e Antigravity IDE. Os mecanismos testados (sandbox do Codex, `run_command`/job do AGY) são os mesmos que as UIs usam para comandos, mas a validação visual nas UIs continua como gate próprio (T12).
- O que o usuário digitar na janela depois do primeiro turno não entra no resultado.
- Uso de tokens só era informado em chats novos (os contadores são cumulativos por sessão). Desde 29/12/2026 a ponte informa também o do turno retomado.

## Worktree e dependências (29/12/2026)

Binário compilado da branch `feat/worktree-and-dependencies`, janelas interativas, repositório descartável com uma mudança não commitada em `config.txt`. As três tarefas foram disparadas juntas, com `--worktree`; as duas últimas com `--depends-on versao`.

| Tarefa | Worker | Modelo observado | Total desde o disparo | Resultado |
| --- | --- | --- | --- | --- |
| `versao` | Antigravity | `gemini-helium-low` | 28 s | Patch só com `versao=2` |
| `extra` | Claude | `claude-sonnet-5-6` | 76 s | Patch só com `extra=ok` |
| `nome` | Codex | `gpt-6.1-sol` | 187 s | Patch só com `nome=mercado` |

- `extra` e `nome` só começaram depois do fim de `versao` e repetiram a palavra-chave que só existia na resposta dela.
- A mudança não commitada apareceu nas três cópias; o arquivo original ficou intacto.
- Os três patches mexem em linhas vizinhas: depois de aplicar o primeiro, `git apply` recusou os outros sem alterar o arquivo.
- No Codex, passou cerca de 1 min entre abrir a janela e começar a sessão. O `config.toml` dele ganhou `trust_level = "trusted"` para a pasta do repositório original, e não para a do worktree; o provável é que a janela tenha esperado a resposta à pergunta de confiança.

## Aviso automático ao chat do Codex (29/12/2026)

Codex Desktop 26.1218.6710.0, `codex-cli 0.180.0`, conversa descartável aberta no app, com sandbox somente leitura e `approval_policy: never`. Worker Antigravity (`gemini-helium-low`), binário da branch `feat/wake-codex-chat`.

| Ensaio | Resultado |
| --- | --- |
| `codex queue` direto na conversa aberta | O chat respondeu sozinho em 18 s |
| `delegate --detach`, 1ª versão | O aviso chegou, mas o `collect` não achou o resultado |
| `delegate --detach`, com `--state-dir` no comando | Aviso 17 s depois do fim do worker; resposta correta aos 42 s, sem intervenção |

- Causa da falha: no sandbox do Codex Desktop, `%LOCALAPPDATA%` vira uma pasta privada do app (`Packages\openai.codex_…\AC\#!sandbox.{…}`). Em `codex sandbox`, fora do app, ela não muda, e o mesmo comando funciona.
- Não testado: conversa fechada, chat ocupado, TUI do Codex, macOS e Linux.
