# Milestones - Shadow API

Ordem de entrega dos próximos marcos. Cada marco agrupa itens do [todo.md](todo.md), que continua sendo o checklist detalhado; aqui ficam o objetivo, o escopo e o critério de pronto. Atualize o status ao fechar cada item.

Status: `concluído`, `em andamento`, `próximo`, `planejado`.

| Marco | Objetivo | Status |
|---|---|---|
| [M0](#m0--estabilização-do-mvp) | Runs nunca ficam presas e o banco tem as constraints certas | concluído (PR #2) |
| [M1](#m1--ambiente-de-teste-reproduzível) | Mock API, CI e teste de ponta a ponta automatizado | em andamento (mock pronto) |
| [M2](#m2--comparação-confiável) | O diff pega toda regressão relevante, sem falso positivo | próximo |
| [M3](#m3--contrato-da-api-consistente) | API responde corretamente para recursos inexistentes | planejado |
| [M4](#m4--execução-assíncrona) | Suites longas rodam sem depender da requisição HTTP | planejado |
| [M5](#m5--steps-encadeados) | Valores de uma resposta alimentam os steps seguintes | planejado |
| [M6](#m6--pronto-para-expor) | Seguro para rodar fora do ambiente de teste | planejado |

Já entregue: MVP completo (suites, steps, DUAL/SINGLE, snapshots, diff JSON/texto, deltas, SQLite/Postgres, Docker, OpenAPI, collection Postman) o PR #1 (respostas completas em `/diffs`, erros 404/405 padronizados, correção do Swagger UI, documentação em `context/`) e o PR #2 (M0).

---

## M0 — Estabilização do MVP

**Objetivo:** nenhuma run fica presa em `RUNNING`, e todo banco tem as mesmas constraints.

**Escopo (PR #2):**
- Status `FAILED` com motivo em `error`, inclusive quando o cliente desconecta.
- Erro ao salvar o status da run responde 500 em vez de ser ignorado.
- Migration `003` com `FAILED`, `error_message` e as constraints que faltavam em bancos antigos.
- Migrations separadas em `migrations/sqlite` e `migrations/postgres`.

**Pronto quando:** o PR #2 está mergeado na `main`. Concluído.

**Confirmado pelo mock (30/11, antes do PR #2):** uma run DUAL com a base B inalcançável, ou com o cenário `slow` acima do `timeout_ms`, respondia 500 sem o id da run e deixava a run em `RUNNING`, sem como encontrá-la depois. É exatamente o que o PR #2 corrigiu.

---

## M1 — Ambiente de teste reproduzível

**Objetivo:** qualquer mudança no runner ou no diff pode ser validada de ponta a ponta, localmente e no CI, sem depender de APIs externas.

**Escopo:**
- [x] **Mock API** (`cmd/mockapi`, ver [documentation/mock-api.md](../documentation/mock-api.md)): dois lados (A em `:9001`, B em `:9002`); o header `X-Mock-Scenario` escolhe como B difere de A (`same`, `body`, `ignored`, `status`, `array`, `text`, `slow`, `large`); `PUT /__mock/side` troca o lado de uma porta para simular um deploy no modo SINGLE. Perfil `mock` no Docker Compose.
- **CI no GitHub Actions:** `gofmt -l`, `go vet` e `go test ./...` em todo PR. Hoje o repositório não tem CI.
- **Teste de ponta a ponta automatizado:** um teste Go que sobe o mock e roda os cenários pelo Shadow API, conferindo `passed` e os deltas de cada um.
- **Testes unitários** de `runner` e `sqlrepo`.

**Pronto quando:** um PR que quebre o diff faz o CI falhar, e cada cenário do mock tem o resultado esperado verificado automaticamente.

---

## M2 — Comparação confiável

**Objetivo:** o diff detecta toda regressão relevante e não acusa diferença onde não há. É o que a ferramenta promete.

**Escopo:**
- [x] **Status HTTP e headers no diff:** status diferente reprova o step; headers são comparados (menos os de `runner.ignore_headers`) e aparecem como `same`/`diff` em `comparison`, sem reprovar. `/diffs` devolve as duas respostas completas, com headers.
- **Truncamento:** marcar quando o body foi cortado por `max_body_bytes`, gravar o tamanho real em `bytes` e não comparar JSON truncado como texto.
- **`ignore_json_paths` com arrays e curingas:** `$.items[0].ts`, `$.items[*].id`.
- [x] **Ordem determinística no `diff_json`:** chaves ordenadas; diffs devolvidos na ordem de posição dos steps.
- **Arrays:** avaliar comparação que não gere uma cascata de diferenças quando um item é inserido no início.

- **Ruído de latência:** o cenário `same` mostrou `delta_latency_ms` de -11 ms só pela primeira conexão. Documentar a margem esperada antes de qualquer threshold de latência.

**Resultado atual na `main`** (mock, modo DUAL):

| Cenário | Hoje | Esperado ao fim do M2 |
|---|---|---|
| `same`, `ignored`, `slow` | passa | passa |
| `body`, `text` | falha | falha |
| `status` (200 vs 500) | falha pelo status (PR #6) | falha pelo status |
| `large` (bodies diferentes após 1 MiB) | **passa**: os dois são cortados no mesmo ponto, o JSON truncado vira texto e os prefixos são iguais | falha, ou fica marcado como truncado |
| `array` (1 item inserido no início) | falha com 7 diferenças | falha com 1 diferença |

**Pronto quando:** a tabela acima bate com a coluna "Esperado", verificada por teste automatizado, e duas execuções do mesmo diff geram o mesmo `diff_json`.

**Depende de:** M1 (mock e teste de ponta a ponta), para provar cada mudança.

---

## M3 — Contrato da API consistente

**Objetivo:** a API responde corretamente quando o recurso não existe e permite limpar o que foi criado.

**Escopo:**
- `PUT` e `DELETE /steps/{id}` respondem 404 para step inexistente.
- `GET` e `POST /suites/{id}/steps` validam a suite e respondem 404.
- [x] `DELETE /suites/{id}`: apaga a suite com steps, runs, snapshots e diffs numa transação, sem depender do `ON DELETE CASCADE`; `404` se não existe, `409` se uma run está `RUNNING`.
- Atualizar a collection Postman com `FAILED` e com os cenários do mock; decidir a remoção do `postman_collection.json` antigo.

**Pronto quando:** OpenAPI, handlers e collection descrevem as mesmas respostas, com teste para cada 404 novo.

---

## M4 — Execução assíncrona

**Objetivo:** suites longas rodam sem estourar timeout de proxy e sem depender de o cliente ficar conectado.

**Escopo:**
- `POST /runs/dual`, `/runs/single/start` e `/continue` respondem `202` com a run em `RUNNING`; a execução segue em background com contexto próprio; o cliente acompanha por `GET /runs/{id}`.
- Na inicialização, marcar como `FAILED` as runs que ficaram em `RUNNING` porque o processo parou.
- Timeout total por run, configurável.
- Avaliar cancelamento de uma run em andamento.
- `latestSnapshot` deixa de listar todos os snapshots da run a cada step.

**Pronto quando:** uma suite com o cenário `slow` responde imediatamente, a run termina em `COMPLETED` ou `FAILED` sozinha, e reiniciar a API no meio de uma run não deixa nada preso em `RUNNING`.

**Depende de:** M0 (status `FAILED`). Muda o contrato das respostas, então exige atualizar OpenAPI e collection.

---

## M5 — Steps encadeados

**Objetivo:** testar fluxos reais, como login seguido de chamadas autenticadas, em que um step usa valores da resposta anterior.

**Escopo:**
- Executar `extractors_json`: extrair valores da resposta de um step (JSONPath) para variáveis da run.
- Substituir variáveis no `path`, nos headers e no body dos steps seguintes.
- Extrair separadamente de cada lado (A/B, BEFORE/AFTER), já que os valores podem diferir.
- Validar o formato de `extractors_json` na criação do step.

**Pronto quando:** uma suite de dois steps no mock, em que o segundo usa um id devolvido pelo primeiro, roda em DUAL e SINGLE.

**Depende de:** M1 (o mock precisa de um cenário que devolva ids).

---

## M6 — Pronto para expor

**Objetivo:** poder rodar o serviço fora de uma rede de teste.

**Escopo:**
- CORS configurável (origens permitidas) em vez de `*`.
- Allowlist de hosts para `base_a`, `base_b` e `base`, contra SSRF.
- Mascarar dados sensíveis (tokens, headers de autenticação, campos configuráveis) nos bodies salvos e devolvidos em `/diffs`.
- Avaliar autenticação da própria API.

**Pronto quando:** a configuração padrão de produção bloqueia origem e host fora da lista, e um token presente em uma resposta não aparece em `/diffs`.

---

## Depois dos marcos (pós-MVP)

Ideias do planejamento original, sem ordem definida: paralelismo controlado por step, thresholds de latência e tamanho, exportação de runs, UI de visualização, armazenamento externo para bodies grandes, logs estruturados por run e step.
