# Regras de código — RBDS CRM Backend

Este documento define como implementar e alterar código neste repositório. Ele descreve a arquitetura observada e estabelece regras para código novo. Quando um exemplo existente divergir destas regras, trate-o como legado/variação, não como precedente obrigatório; evite refatorar áreas não relacionadas.

## 1. Stack e organização

O backend é escrito em Go, usa Echo para HTTP, `sqlx` para MySQL e registra dependências manualmente. Preserve a organização existente:

| Caminho | Responsabilidade |
| --- | --- |
| `cmd/api/` | Inicialização do processo e composição das dependências. |
| `internal/app/` | Configuração do Echo, middleware e registro das rotas. |
| `internal/api/` | Handlers HTTP: bind, validação de entrada, chamada do service e resposta/status HTTP. |
| `internal/dto/` | DTOs de entrada/saída HTTP e DTOs usados para integrações externas. |
| `internal/service/` | Casos de uso, regras de negócio, orquestração e conversões entre DTOs e tipos da aplicação. |
| `internal/repository/` | Interfaces de persistência, parâmetros de consulta e implementação com `sqlx`. |
| `internal/types/` | Tipos de dados/domínio que podem ser mapeados do banco e serializados. |
| `internal/database/queries/` | Constantes SQL organizadas por assunto. |
| `internal/database/` | Conexão e recursos de banco, incluindo `WithTx`. |
| `migrations/` | Alterações versionadas de esquema. |

Fluxo de referência:

```text
HTTP → rota (internal/app) → handler (internal/api)
     → DTO → service → interface do repository
     → implementação do repository → query SQL → MySQL

Resposta: MySQL → repository/types → service (regra/conversão)
         → DTO de resposta, quando necessário → handler → JSON HTTP
```

Handlers não devem acessar SQL diretamente. Services não devem depender de `*sqlx.DB` nem montar SQL. Queries não devem conter regras de transporte HTTP.

## 2. Convenções gerais de Go

- Mantenha os nomes, estilo, idioma predominante e organização dos pacotes existentes. Identificadores e código em inglês; mensagens já existentes podem estar em português.
- Formate arquivos Go com `gofmt`.
- Retorne erros explicitamente; não descarte erros de bind, validação, banco, conversão, leitura de body ou serialização.
- Acrescente contexto aos erros com `fmt.Errorf("...: %w", err)` quando for útil para diagnóstico e preserve a cadeia para `errors.Is`/`errors.As`.
- Propague `context.Context` do handler ao service e ao repository, usando operações `...Context` do `sqlx`. Não substitua o contexto da requisição por `context.Background()` no fluxo HTTP.
- Evite abstrações sem uso concreto. Siga construtores e interfaces já estabelecidos.
- Não misture mudanças de formatação ou refatorações não relacionadas à tarefa.

## 3. API, rotas e handlers

### Rotas e dependências

- Registre endpoints em `internal/app/routes.go`, agrupando-os por recurso e respeitando os grupos/middlewares existentes. Atualmente `/api/v1` recebe middleware JWT; endpoints públicos de webhook/OAuth são registrados fora desse grupo. Confirme a política correta para cada endpoint antes de registrá-lo.
- Instancie handlers com seus services por construtor (`New...Api`) e conecte dependências explicitamente na composição já existente. Não introduza container de DI.
- Use métodos HTTP de acordo com a operação e preserve contratos de rota existentes.

### Responsabilidade do handler

Um handler deve ser fino e previsível:

1. criar o DTO adequado para a operação;
2. fazer bind de parâmetros de rota, query string e/ou body;
3. retornar `400 Bad Request` se o bind falhar;
4. chamar `c.Validate` e retornar `400` se a validação falhar;
5. obter identidade/claims de autenticação do contexto Echo quando necessário;
6. chamar o service com `c.Request().Context()`;
7. mapear o erro para status HTTP apropriado sem expor detalhes internos;
8. construir a resposta pelo padrão existente.

Exemplo do padrão deste repositório:

```go
func (api *EntityApi) FindByID(c echo.Context) error {
    req := new(dto.FindEntityByIDReq)
    if err := c.Bind(req); err != nil {
        return JSONError(c, http.StatusBadRequest, err.Error())
    }
    if err := c.Validate(req); err != nil {
        return JSONError(c, http.StatusBadRequest, err.Error())
    }

    entity, err := api.service.FindByID(c.Request().Context(), req.ID)
    if err != nil {
        // Classifique not found/validação de domínio/erro interno conforme contrato.
        return JSONError(c, http.StatusInternalServerError, "falha ao buscar entidade")
    }
    return JSONResponse(c, http.StatusOK, entity)
}
```

- Use `JSONResponse` de `internal/api/response.go` para o envelope de sucesso `{ "success": true, "data": ... }` (o campo `data` é omitido se não houver dado). `JSONError` produz `{ "error": "..." }`.
- Use `201 Created` para criação, `200 OK` para leitura/alteração com resposta e o status compatível com o contrato para exclusão/ações sem corpo. Não retorne `200` automaticamente para qualquer operação.
- Não devolva erro SQL, stack trace, credencial, token, segredo ou resposta interna de integração ao cliente. Registre contexto seguro no servidor e devolva mensagem pública adequada. O padrão legado às vezes envia `err.Error()` diretamente; para código novo, não exponha mensagens que possam conter detalhes internos.
- Não use `c.Get("user_id").(int64)` sem garantir tipo e presença se a origem puder variar. Trate identidade ausente/inválida de acordo com o middleware e a política de autenticação.
- Campos de auditoria e identidade (`created_by`, `updated_by`, autor etc.) devem vir de claims/contexto autenticado, nunca ser confiados ao body sem regra explícita.
- Faça autorização e validação de propriedade/escopo no caso de uso quando o usuário só puder acessar determinados registros; autenticação por si só não autoriza o recurso.

## 4. DTOs, bind e validação

### Definição e tags

- Defina DTOs em `internal/dto/`, nomeando-os por operação/recurso (`Create...Req`, `Update...Req`, `Search...Req`, `...Resp`). Não reutilize um DTO de saída como DTO de entrada sem motivo explícito.
- Use tags de acordo com a origem e o destino do dado:
  - `param:"id"` para parâmetro de rota Echo;
  - `query:"limit"` para query string;
  - `json:"name"` para JSON no body e/ou representação JSON, conforme a operação;
  - `validate:"..."` para as regras aplicadas pelo validador.
- Os handlers existentes usam `c.Bind(req)` para fazer o bind dos DTOs. Exemplos: `internal/api/entity.go`, `internal/api/contract.go` e `internal/api/project.go`. Mantenha o padrão de bind do Echo e certifique-se de que as tags correspondam exatamente aos nomes registrados na rota e ao contrato HTTP.
- Use DTO de entrada com campos explícitos e tipados; evite receber body genérico (`map[string]any`) para dados de negócio.
- Não aceite do cliente propriedades que sejam controladas pelo servidor (IDs de auditoria, status derivados, campos de sistema), exceto quando o contrato e a regra de negócio permitirem.

### Validação

- A validação é executada pelo `c.Validate(req)`. O validador Echo é registrado em `internal/app/validator.go` e usa `go-playground/validator` com traduções `pt_BR`.
- Marque campos obrigatórios com `required`, limites/faixas com regras como `min`, `max`, `gt`, `gte` e enums com `oneof=...`. Use `omitempty` quando o campo for opcional e as outras regras só devam valer quando ele estiver presente. Exemplos reais estão em `internal/dto/attachment.go`, `internal/dto/bank_details.go` e `internal/dto/contract.go`.
- Valide identificadores positivos (`gt=0`) quando aplicável, tamanho de strings e valores enumerados no DTO; valide relações entre campos, estado atual e regras que dependem de persistência no service.
- Não confunda bind com validação: bind converte dados HTTP para tipos Go; validate verifica regras declaradas. Ambos devem ser verificados antes de executar o caso de uso.
- Tipos não ponteiro com valor zero podem não distinguir campo omitido de valor explicitamente zero. Para atualizações parciais ou campos nullable, escolha conscientemente ponteiro/tipo apropriado e defina a semântica de omitido, `null` e valor vazio. Não assuma que `omitempty` resolve essa distinção.
- Em filtros, aplique defaults e limites máximos no service (ou valide no DTO) para evitar consultas sem limite ou excessivamente custosas.
- O validador traduz os nomes usando a tag `json`; para erros legíveis, mantenha nomes JSON corretos nos DTOs. Observe que alguns DTOs têm campos somente de rota/query; escolha tags compatíveis com o nome que deve aparecer nos erros.

## 5. Services e casos de uso

- Declare um service por área/caso de uso em `internal/service/`. Guarde interfaces dos repositories (e outros serviços/clients necessários) como dependências privadas e injete-as pelo construtor.
- Métodos de operações iniciadas por HTTP recebem `context.Context` como primeiro parâmetro após o receiver.
- O service é responsável por regras de negócio, autorização ligada ao domínio, defaults, normalização, coordenação entre repositories/integrações, montagem de parâmetros de persistência e transformação do resultado para o contrato de resposta.
- Não replique no service validação estrutural já atendida pelo DTO, mas revalide invariantes importantes no domínio. Nunca dependa exclusivamente de validação do cliente para proteger integridade.
- Converta DTO de entrada em `internal/types` ou em parâmetros específicos do repository. Não passe o contexto Echo (`echo.Context`) para camadas internas.
- Encapsule dependências externas com timeout e contexto; confira status e formato das respostas, feche bodies e não faça logging de tokens/segredos.
- Retorne erros identificáveis para resultados de domínio esperados (por exemplo, não encontrado ou conflito), para que handler possa mapear corretamente o HTTP. Preserve erros subjacentes quando aplicável.
- Para busca paginada, aplique limite padrão e máximo, ordenação determinística e uma estratégia consistente de cursor. O repositório usa em vários pontos `limit + 1` para detectar próxima página; remova o item extra antes de montar a resposta e só produza cursor quando houver próxima página.

## 6. Repositories e passagem de dados para o service

### Interface e implementação

- Declare a interface pública do repository em `internal/repository/` e implemente-a com tipo concreto privado que guarda `*sqlx.DB`. O service deve depender da interface, não da implementação.
- Construa o repository por `New...Repository(db)` e retorne a interface, como nos exemplos `EntityRepository` e `ProjectRepository`.
- Métodos recebem `context.Context` e usam `GetContext`, `SelectContext`, `NamedExecContext` ou equivalentes. Acrescente contexto útil aos erros.
- Repositories são responsáveis por persistência e mapeamento SQL↔Go, não por regras de negócio nem por gerar respostas HTTP.
- Para resultados únicos, mapeie para uma variável do tipo apropriado e retorne `*types.X` (ou `nil, nil` quando “não encontrado” for resultado normal e convencionado). Para coleções, retorne `[]types.X`, inicializando slice vazia quando o contrato exigir `[]` em vez de `null`.
- Trate `sql.ErrNoRows` explicitamente quando a ausência for esperada: converta para `nil, nil` ou erro de domínio conforme o contrato interno; não esconda erros diferentes como “não encontrado”.
- Se `INSERT` precisa devolver o ID, obtenha `LastInsertId` e atualize o tipo passado por ponteiro, seguindo o padrão de `ProjectRepository.Create`/`EntityRepository.Create`.

### Como os dados chegam ao service

O caminho normal de leitura é:

1. O repository executa a query SQL via `sqlx`.
2. Colunas do `SELECT` são associadas a campos compatíveis do struct de `internal/types`, usando tags `db:"nome_da_coluna"` e/ou o mapeamento `sqlx`.
3. O repository retorna o tipo (ponteiro) ou slice junto com `error`.
4. O service recebe o retorno, verifica **primeiro o erro**, aplica regras/conversões/associações necessárias e devolve o resultado ao handler.
5. O handler escolhe status e serializa o DTO/tipo para JSON.

Exemplo simplificado:

```go
// repository
func (r *entityRepository) FindByID(ctx context.Context, id int64) (*types.Entity, error) {
    var entity types.Entity
    if err := r.db.GetContext(ctx, &entity, queries.FindEntityByID, id); err != nil {
        if errors.Is(err, sql.ErrNoRows) {
            return nil, nil // somente se ausência for resultado esperado neste contrato
        }
        return nil, fmt.Errorf("falha ao buscar entidade %d: %w", id, err)
    }
    return &entity, nil
}

// service
func (s *EntityService) FindByID(ctx context.Context, id int64) (*types.Entity, error) {
    entity, err := s.repo.FindByID(ctx, id)
    if err != nil {
        return nil, fmt.Errorf("falha ao buscar entidade: %w", err)
    }
    if entity == nil {
        return nil, ErrEntityNotFound
    }
    return entity, nil
}
```

Se o repository devolver `nil, nil`, o service deve decidir o significado de negócio; não dereferencie antes de testar `nil`. Se o repository já devolver `sql.ErrNoRows`, trate-o conscientemente no service/handler; mantenha uma convenção consistente dentro do mesmo recurso.

### Parâmetros de repository

- Para filtros e parâmetros que não pertencem ao modelo persistido, crie tipos `...Params` próximos à implementação do repository, com tags `db:"..."` para bind nomeado.
- Converta opcionalidade explicitamente. Neste código existem `sql.NullString`, `sql.NullInt64` e `sql.NullTime`; `Valid:false` representa ausência/SQL `NULL`. Use `sql.Null*` quando a query precisar distinguir valor ausente/nulo do valor zero.
- Evite fazer o repository depender de DTO HTTP, salvo legado já existente que não valha alterar fora do escopo. Para código novo, o service deve traduzir DTO para tipos/params internos antes de chamar o repository.

## 7. Queries SQL e banco

- Mantenha SQL em constantes de `internal/database/queries/`, em arquivos agrupados por recurso. Use nomes descritivos (`CreateEntity`, `FindEntityByID`, `SearchEntities`).
- Use placeholders posicionais (`?`) ou nomeados (`:nome`) e parâmetros do driver/`sqlx`. Nunca concatene ou interpole entrada externa em SQL.
- Queries nomeadas devem manter consistência entre placeholder, campo e tag `db`. Queries posicionais devem manter ordem dos argumentos e placeholders alinhada.
- Selecione colunas explicitamente e alinhe aliases/nomes às tags `db` do tipo de destino. Não use `SELECT *` em novas consultas.
- Para filtros opcionais, faça a semântica explícita na query e passe parâmetros válidos/nulos corretamente. Lembre-se de que `IFNULL(:campo, campo)` preserva o valor atual quando o parâmetro é `NULL`; não permite, por si só, distinguir “não alterar” de “limpar”.
- Nunca aceite nome de coluna, direção de ordenação ou fragmento SQL diretamente do request. Mapeie valores aceitos por whitelist no service (há exemplo de whitelist para sort em `internal/dto/contract.go`) e use apenas fragmentos constantes conhecidos.
- Considere índices, joins, duplicação de linhas e volume retornado ao alterar queries; não introduza N+1. Faça paginação e ordenação estáveis quando a lista puder crescer.
- Mudanças de esquema devem vir com migration em `migrations/`, compatível com deploy e dados existentes. Não dependa apenas de `schema.sql` para alteração de ambiente.
- Para invariantes que precisam sobreviver a concorrência, prefira constraints no banco além de checagens prévias no service (por exemplo, unicidade). Trate conflitos de constraint de modo claro.

## 8. Transações

- Use transação quando várias escritas precisarem ser atômicas; mantenha o limite transacional próximo da operação de persistência.
- O helper `database.WithTx(ctx, db, fn)` inicia, faz rollback em erro e commit em sucesso.
- **Dentro do callback, todas as consultas devem usar `tx`**, não `r.db`; caso contrário elas ficam fora da transação e a atomicidade é perdida. Padrão correto:

```go
return database.WithTx(ctx, r.db, func(tx *sqlx.Tx) error {
    if _, err := tx.NamedExecContext(ctx, queries.FirstWrite, params); err != nil {
        return fmt.Errorf("falha na primeira gravação: %w", err)
    }
    if _, err := tx.NamedExecContext(ctx, queries.SecondWrite, params); err != nil {
        return fmt.Errorf("falha na segunda gravação: %w", err)
    }
    return nil
})
```

Há código existente em `internal/repository/entity.go` que abre `WithTx` mas executa operações por `r.db`. Não replique esse padrão; corrija-o apenas quando fizer parte do escopo da mudança.

## 9. Tipos, nulabilidade e serialização

- Tipos de `internal/types` frequentemente carregam tags `db` e `json`; adicione/ajuste ambas quando o tipo for usado para leitura SQL e resposta JSON.
- Use ponteiros para campos nullable quando a distinção `NULL`/valor for necessária. `sql.Null*` aparece em alguns tipos e pode exigir conversão antes de serialização: verifique o JSON produzido, não assuma que `omitempty` transforma `sql.NullString` em string simples ou omite seu valor.
- Não exponha campos internos/sensíveis: use `json:"-"` ou um DTO de resposta dedicado. Em particular, caminhos/keys internos de storage, credenciais e dados de autorização não devem sair na API.
- JSON armazenado como `[]byte` deve ser validado/serializado intencionalmente. O repositório já possui tipos e `MarshalJSON` próprios para alguns campos; siga o padrão local necessário para não enviar JSON como string/base64 acidentalmente.
- Evite devolver diretamente um struct persistente se ele contiver dados que não pertencem ao contrato externo; construa DTO de resposta quando necessário.

## 10. Testes e validação

- Não há arquivos `*_test.go` no repositório no momento da inspeção. Para novas regras de negócio, acrescente testes unitários para o service e testes relevantes de handler/repository quando viável; não omita testes só porque ainda não há convenção consolidada.
- Teste caminho de sucesso, entrada inválida, não encontrado, conflito/regra de negócio, falha do repository e limites de paginação/nulos relevantes.
- Execute validações focadas na alteração e, quando possível, `go test ./...`, `go vet ./...` e `gofmt` nos arquivos alterados. Não declare uma validação como aprovada sem executá-la.
- Se uma validação não puder rodar por dependência, ambiente ou banco, registre a limitação com precisão.

## 11. Checklist de implementação

- [ ] Rota adicionada ao grupo correto e protegida pelo middleware apropriado.
- [ ] Handler limita-se a bind, validate, contexto/autenticação, chamada e resposta.
- [ ] DTO usa tags corretas (`param`, `query`, `json`, `validate`) e distingue valores ausentes quando necessário.
- [ ] Service aplica defaults, regras de negócio, autorização e conversões.
- [ ] Repository interface e implementação recebem contexto e retornam dados/error de forma consistente.
- [ ] SQL está em `internal/database/queries/`, parametrizada, com aliases/campos alinhados.
- [ ] Valores externos nunca são concatenados no SQL e ordenação dinâmica usa whitelist.
- [ ] Escritas compostas usam a mesma `tx` em todas as consultas.
- [ ] Erros são classificados sem vazar informação interna; resultados nulos são tratados.
- [ ] Migration adicionada se houver mudança de esquema.
- [ ] Testes e comandos de validação relevantes foram executados.
