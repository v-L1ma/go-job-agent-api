-- name: GetJobs :many

/*
 * =====================================================================
 * GetJobs — listagem paginada de vagas com scoring híbrido.
 *
 * Estratégia de performance (a query original era O(tabela) com
 * to_tsvector+unaccent re-feitos por keyword/level e SEM índice para a
 * distância de cosseno):
 *
 * 1) search_config: embedding + keywords + levels da busca do usuário (1 linha).
 * 2) jobs_deduped: o scraper externo re-insere a MESMA vaga a cada execução
 *    (UUID novo, sem unicidade em ("Platform","PlataformJobId")). Usamos
 *    DISTINCT ON para manter apenas a cópia MAIS RECENTE (CreatedAt DESC,
 *    desempate por Id). O dedupe roda ANTES do overfetch de candidatos para
 *    não gastar slots de candidato com duplicatas. Os filtros baratos
 *    (platform/stack/company/NOT EXISTS de candidaturas) são aplicados aqui
 *    para reduzir o volume dentro do DISTINCT ON; para "stack"/"company" a
 *    cópia mantida é a mais recente que PASSA no filtro (para "Platform" o
 *    resultado é idêntico ao de deduplicar antes, pois Platform faz parte da
 *    chave de dedupe).
 * 3) candidates: OVERFETCH — ordena os pré-candidatos pela distância de
 *    cosseno no TÍTULO (`<=>`, cosine distance) com LIMIT 1000. No estado
 *    atual essa ordenação roda com SEQUENTIAL SCAN: os embeddings do Gemini
 *    têm 3072 dimensões e o pgvector limita índices HNSW/IVFFlat a 2000,
 *    então não existe (nem pode existir) índice HNSW em "TitleEmbedding"
 *    (ver schema.sql / migrations/001_jobs_indexes.sql). É aceitável: uma
 *    distância de cosseno por linha é barata perto do gargalo antigo de
 *    tsvector. SE um dia os embeddings forem regerados com dimensionalidade
 *    <= 2000 (ex.: 768 — exige re-sincronizar Jobs E SearchQueries, pois o
 *    pgvector rejeita `<=>` entre vetores de dimensões diferentes), aí vale
 *    recriar o HNSW "IX_Jobs_TitleEmbedding" para acelerar este overfetch.
 *    O score FINAL (híbrido) é reordenado depois, sobre esses candidatos.
 *    Linhas sem TitleEmbedding têm distância NULL e, com ASC
 *    (NULLS LAST), caem no fim do overfetch — aceitável: sem embedding não há
 *    score semântico e o score de keyword/level sozinho vence no máximo 0.3.
 * 4) jobs_normalized: pré-computa UMA VEZ POR LINHA os tsvector do título e
 *    da descrição. Era o maior gargalo de CPU: a query antiga reexecutava
 *    to_tsvector('simple', unaccent(...)) por CADA keyword e CADA level
 *    (ex.: 5 keywords × 2 + 3 levels × 2 = 16 chamadas por vaga, cada uma
 *    varrendo descrições de vários KB).
 * 5) jobs_scored / final_jobs: scoring IDÊNTICO ao anterior — embedding
 *    (70% título / 30% descrição), keyword (1.0 título / 0.4 descrição),
 *    level (1.0 título / 0.3 descrição) e score final 0.7/0.2/0.1. A
 *    semântica de PHRASE MATCH é preservada: tsquery pré-computado +
 *    phraseto_tsquery apenas no termo curto (keyword/level).
 * 6) SELECT final: apenas as colunas usadas pelo handler + "similarity"
 *    (obrigatória para o cursor) — NUNCA TitleEmbedding /
 *    DescriptionEmbedding / SearchQueryEmbedding / Keywords / Levels
 *    (vários KB de I/O desperdiçado por linha no retorno anterior).
 */
WITH search_config AS (
    SELECT
        sq."Keywords",
        sq."Levels",
        sq."SearchQueryEmbedding"
    FROM "UserSearchQueries" usq
    JOIN "SearchQueries" sq
        ON sq."Id" = usq."SearchQueryId"
    WHERE usq."UserId" = $1
      AND sq."Active" = true
    LIMIT 1
),
jobs_deduped AS (
    /*
     * Dedupe de jobs re-scrapeadas: mesma ("Platform","PlataformJobId") →
     * mantém a mais recente. DISTINCT ON exige que o ORDER BY comece pelas
     * colunas da chave; "CreatedAt" DESC, "Id" DESC escolhe a cópia vencedora.
     */
    SELECT DISTINCT ON (j."Platform", j."PlataformJobId")
        j."Id",
        j."PlataformJobId",
        j."Title",
        j."Description",
        j."Url",
        j."IsApplied",
        j."Status",
        j."Active",
        j."CreatedBy",
        j."CreatedAt",
        j."LastModifiedBy",
        j."LastModifiedAt",
        j."Platform",
        j."Company",
        j."TitleEmbedding",
        j."DescriptionEmbedding"
    FROM "Jobs" j
    WHERE (
        sqlc.narg('platform')::text IS NULL
        OR j."Platform" = sqlc.narg('platform')::text
    )
    /*
     * Filtros de texto (case-insensitive) aplicados ANTES do overfetch e da
     * comparação do cursor — a paginação por cursor continua estável porque o
     * cursor sempre percorre o MESMO conjunto filtrado.
     *
     * "stack" casa com o TÍTULO da vaga (o rótulo da UI é "Cargo ou Stack").
     */
    AND (
        sqlc.narg('stack')::text IS NULL
        OR j."Title" ILIKE '%' || sqlc.narg('stack')::text || '%'
    )
    AND (
        sqlc.narg('company')::text IS NULL
        OR j."Company" ILIKE '%' || sqlc.narg('company')::text || '%'
    )
    AND NOT EXISTS (
        SELECT 1
        FROM "Applications" a
        WHERE a."JobId" = j."Id"
          AND a."UserId" = $1
    )
    AND NOT EXISTS (
        SELECT 1
        FROM "Applications" a
        WHERE a."JobId" = j."Id"
          AND a."Status" = 'closed'
    )
    ORDER BY j."Platform", j."PlataformJobId", j."CreatedAt" DESC, j."Id" DESC
),
candidates AS (
    /*
     * Overfetch de pré-candidatos por proximidade de cosseno no título.
     * O LIMIT alto demais custa I/O; baixo demais descarta vagas que
     * pontuariam bem no score híbrido (keyword/level podem resgatar vagas
     * fora do top-N semântico puro). 1000 é o ponto de equilíbrio inicial.
     *
     * Esta ordenação por `<=>` roda com SEQUENTIAL SCAN (sem índice HNSW):
     * os embeddings do Gemini têm 3072 dimensões e o pgvector limita
     * HNSW/IVFFlat a 2000. Se um dia forem regerados com dimensionalidade
     * <= 2000 (exige re-sincronizar Jobs e SearchQueries), recriar o índice
     * HNSW em "TitleEmbedding" acelera este passo (ver schema.sql).
     */
    SELECT
        d."Id",
        d."PlataformJobId",
        d."Title",
        d."Description",
        d."Url",
        d."IsApplied",
        d."Status",
        d."Active",
        d."CreatedBy",
        d."CreatedAt",
        d."LastModifiedBy",
        d."LastModifiedAt",
        d."Platform",
        d."Company",
        d."TitleEmbedding",
        d."DescriptionEmbedding"
    FROM jobs_deduped d
    CROSS JOIN search_config sq
    WHERE d."TitleEmbedding" IS NOT NULL
    ORDER BY d."TitleEmbedding" <=> sq."SearchQueryEmbedding"
    LIMIT 1000
),
jobs_normalized AS (
    SELECT
        c."Id",
        c."PlataformJobId",
        c."Title",
        c."Description",
        c."Url",
        c."IsApplied",
        c."Status",
        c."Active",
        c."CreatedBy",
        c."CreatedAt",
        c."LastModifiedBy",
        c."LastModifiedAt",
        c."Platform",
        c."Company",
        c."TitleEmbedding",
        c."DescriptionEmbedding",
        -- tsvector calculado UMA vez por linha (ver comentário no topo).
        to_tsvector('simple', unaccent(COALESCE(c."Title", ''))) AS title_tsv,
        to_tsvector('simple', unaccent(COALESCE(c."Description", ''))) AS desc_tsv
    FROM candidates c
),
jobs_scored AS (
    SELECT
        n."Id",
        n."PlataformJobId",
        n."Title",
        n."Description",
        n."Url",
        n."IsApplied",
        n."Status",
        n."Active",
        n."CreatedBy",
        n."CreatedAt",
        n."LastModifiedBy",
        n."LastModifiedAt",
        n."Platform",
        n."Company",
        /*
         * =====================================================
         * EMBEDDING SCORE
         *
         * 70% título
         * 30% descrição
         * (NULL de embedding → 0, como na query anterior)
         * =====================================================
         */
        (
            COALESCE(
                (
                    1 - (
                        n."TitleEmbedding"
                        <=>
                        sq."SearchQueryEmbedding"
                    )
                ) * 0.70,
                0
            )
            +
            COALESCE(
                (
                    1 - (
                        n."DescriptionEmbedding"
                        <=>
                        sq."SearchQueryEmbedding"
                    )
                ) * 0.30,
                0
            )
        )::double precision AS embedding_similarity,
        /*
         * =====================================================
         * KEYWORD SCORE
         *
         * Keywords no título têm muito mais peso
         * que keywords apenas na descrição.
         * Phrase match via tsvector pré-computado (title_tsv/desc_tsv);
         * só phraseto_tsquery(keyword) é reavaliado por keyword — barato,
         * pois a keyword é curta.
         * =====================================================
         */
        COALESCE(
            (
                SELECT MAX(
                    CASE

                        /*
                         * Match da frase no título
                         */
                        WHEN
                            n.title_tsv
                            @@
                            phraseto_tsquery(
                                'simple',
                                unaccent(keyword)
                            )
                        THEN 1.0

                        /*
                         * Match da frase na descrição
                         */
                        WHEN
                            n.desc_tsv
                            @@
                            phraseto_tsquery(
                                'simple',
                                unaccent(keyword)
                            )
                        THEN 0.4

                        ELSE 0.0

                    END
                )

                FROM unnest(sq."Keywords") AS keyword
            ),
            0
        )::double precision AS keyword_score,
        /*
         * =====================================================
         * LEVEL SCORE
         *
         * Também é um BOOST, não um filtro.
         * =====================================================
         */
        COALESCE(
            (
                SELECT MAX(
                    CASE
                        /*
                         * Nível no título
                         */
                        WHEN
                            n.title_tsv
                            @@
                            phraseto_tsquery(
                                'simple',
                                unaccent(level)
                            )
                        THEN 1.0
                        /*
                         * Nível na descrição
                         */
                        WHEN
                            n.desc_tsv
                            @@
                            phraseto_tsquery(
                                'simple',
                                unaccent(level)
                            )
                        THEN 0.3
                        ELSE 0.0
                    END
                )
                FROM unnest(sq."Levels") AS level
            ),
            0
        )::double precision AS level_score
    FROM jobs_normalized n
    CROSS JOIN search_config sq
),
final_jobs AS (
    SELECT
        s."Id",
        s."PlataformJobId",
        s."Title",
        s."Description",
        s."Url",
        s."IsApplied",
        s."Status",
        s."Active",
        s."CreatedBy",
        s."CreatedAt",
        s."LastModifiedBy",
        s."LastModifiedAt",
        s."Platform",
        s."Company",
        /*
         * =====================================================
         * FINAL SCORE
         *
         * 70% = semântica
         * 20% = keywords
         * 10% = nível
         * =====================================================
         */
        (
            s.embedding_similarity * 0.70
            +
            s.keyword_score * 0.20
            +
            s.level_score * 0.10
        )::double precision AS similarity
    FROM jobs_scored s
)
SELECT
    f."Id",
    f."PlataformJobId",
    f."Title",
    f."Description",
    f."Url",
    f."IsApplied",
    f."Status",
    f."Active",
    f."CreatedBy",
    f."CreatedAt",
    f."LastModifiedBy",
    f."LastModifiedAt",
    f."Platform",
    f."Company",
    f."similarity"
FROM final_jobs f
WHERE (
    sqlc.narg('cursor_similarity')::float IS NULL
    OR (
        f."similarity",
        f."CreatedAt",
        f."Id"
    )
    <
    (
        sqlc.narg('cursor_similarity')::float,
        sqlc.narg('cursor_created_at')::timestamptz,
        sqlc.narg('cursor_id')::uuid
    )
)
AND (
    sqlc.narg('min_similarity')::float IS NULL
    OR f."similarity" >= sqlc.narg('min_similarity')::float
)
AND NOT EXISTS (
    SELECT 1
    FROM "JobEvaluations" je
    WHERE je."UserId" = $1
      AND je."JobId" = f."Id"
      AND je."Liked" = false
)
ORDER BY
    f."similarity" DESC,
    f."CreatedAt" DESC,
    f."Id" DESC
LIMIT $2;

-- name: GetJobsWithoutEmbeddings :many
SELECT j."Id",
  j."Title",
  j."Description"
FROM "Jobs" j
WHERE j."TitleEmbedding" IS NULL
ORDER BY "CreatedAt" DESC
LIMIT 1000;

-- name: AddEmbeddings :exec
UPDATE "Jobs"
SET "TitleEmbedding" = $1, "DescriptionEmbedding" = $2
WHERE "Id" = $3;

-- name: GetJobById :one
SELECT "Id", 
    "Title", 
    "Platform", 
    "Company", 
    "Description",
    "Url", 
    "IsApplied", 
    "Status", 
    "Active" 
FROM "Jobs" 
WHERE "Id" = $1;


-- name: ExistsJobEvaluation :one
SELECT EXISTS (
    SELECT 1
    FROM "JobEvaluations"
    WHERE "UserId" = $1 AND "JobId" = $2
) AS "exists";

-- name: EvaluateJob :exec
INSERT INTO "JobEvaluations" ("UserId", "JobId", "Liked", "Feedback", "Active", "CreatedBy", "CreatedAt", "LastModifiedBy", "LastModifiedAt") 
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: ExistsCvEvaluation :one
SELECT EXISTS (
    SELECT 1
    FROM "CvEvaluations"
    WHERE "UserId" = $1 AND "GeneratedCvId" = $2
) AS "exists";

-- name: EvaluateCv :exec
INSERT INTO "CvEvaluations" ("UserId", "GeneratedCvId", "Liked", "Feedback", "Active", "CreatedBy", "CreatedAt", "LastModifiedBy", "LastModifiedAt") 
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: GetUserById :one
SELECT u."Id", u."Name", "CPF", "Email", "PasswordHash", "AccessFailedCount", "OnboardingCompleted", "LockoutEnd", "LockoutEnabled", "TwoFactorEnabled", "EmailConfirmed", "PhoneNumberConfirmed", COALESCE(r."Name", 'Standard') AS "RoleName"
FROM public."AspNetUsers" as u
LEFT JOIN "UserRoles" ur ON ur."UserId" = u."Id"
LEFT JOIN "Roles" r ON r."Id" = ur."RoleId"
WHERE u."Id" = $1;

-- name: GetUserByEmail :one
SELECT u."Id", u."Name", "CPF", "Email", "PasswordHash", "AccessFailedCount", "OnboardingCompleted", "LockoutEnd", "LockoutEnabled", "TwoFactorEnabled", "EmailConfirmed", "PhoneNumberConfirmed", COALESCE(r."Name", 'Standard') AS "RoleName"
FROM public."AspNetUsers" as u
LEFT JOIN "UserRoles" ur ON ur."UserId" = u."Id"
LEFT JOIN "Roles" r ON r."Id" = ur."RoleId"
WHERE u."Email" ILIKE $1;

-- name: ExistsUserById :one
SELECT EXISTS (
    SELECT 1
    FROM "AspNetUsers"
    WHERE "Id" = $1
) AS "exists";

-- name: ExistsUserByEmail :one
SELECT EXISTS (
    SELECT 1
    FROM "AspNetUsers"
    WHERE "Email" = $1
) AS "exists";

-- name: CreateUser :one
INSERT INTO "AspNetUsers" ("Name", "CPF", "Email", "PasswordHash", "AccessFailedCount", "OnboardingCompleted", "TwoFactorEnabled", "EmailConfirmed", "PhoneNumberConfirmed", "LockoutEnabled")
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10)
RETURNING "Id";

-- name: CreateUserPreferences :exec
INSERT INTO "Preferences" ("UserId", "SimilarityPercent", "Active", "CreatedBy", "CreatedAt", "LastModifiedBy", "LastModifiedAt") 
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: UpdateUserPreferences :exec
UPDATE "Preferences" 
SET "SimilarityPercent" = $2, "Active" = $3, "LastModifiedBy" = $4, "LastModifiedAt" = $5 
WHERE "UserId" = $1;

-- name: FindUserPreferences :one
SELECT EXISTS (
    SELECT 1
    FROM "Preferences"
    WHERE "UserId" = $1
) AS "exists";

-- name: GetUserPreferences :one
SELECT
    u."Id" AS "UserId",
    COALESCE(pref."SimilarityPercent", 0.7) AS "SimilarityPercent",
    COALESCE(sq."Keywords", ARRAY[]::text[]) AS "Keywords",
    COALESCE(sq."Levels", ARRAY[]::text[]) AS "Levels"
FROM "AspNetUsers" u
LEFT JOIN "Preferences" pref
    ON pref."UserId" = u."Id"
    AND pref."Active" = true
LEFT JOIN "UserSearchQueries" usq
    ON usq."UserId" = u."Id"
LEFT JOIN "SearchQueries" sq
    ON sq."Id" = usq."SearchQueryId"
WHERE u."Id" = $1;

-- name: SaveUserCv :exec
INSERT INTO "UserCvs" ("UserId", "UrlFile", "ExtractedText", "Active", "CreatedBy", "CreatedAt", "LastModifiedBy", "LastModifiedAt") 
VALUES ($1, $2, $3, $4, $5, $6, $7, $8);

-- name: GetUserCv :one
SELECT "UserId", 
"UrlFile", 
"ExtractedText", 
"Active", 
"CreatedBy", 
"CreatedAt", 
"LastModifiedBy", 
"LastModifiedAt" 
FROM "UserCvs" WHERE "UserId" = $1;

-- name: GetGeneratedCvById :one
SELECT "UserId", "JobId", "FileName", "ExtractedText"
FROM "GeneratedCvsNew" WHERE "Id" = $1;

-- name: GetGeneratedCvs :many
SELECT cv."Id", "UserId", "JobId", j."Title", cv."FileName", "ExtractedText", cv."CreatedAt"
FROM "GeneratedCvsNew" as cv
LEFT JOIN "Jobs" as j ON cv."JobId" = j."Id" 
WHERE "UserId" = $1;

-- name: SaveGeneratedCV :exec
INSERT INTO "GeneratedCvsNew" ("UserId", "JobId", "FileName", "ExtractedText", "Active", "CreatedBy", "CreatedAt", "LastModifiedBy", "LastModifiedAt") 
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: UpdateUser :exec
UPDATE "AspNetUsers"
SET "Name" = $2, "CPF" = $3, "Email" = $4
WHERE "Id" = $1;

-- name: UpdateUserPassword :exec
UPDATE "AspNetUsers"
SET "PasswordHash" = $2
WHERE "Id" = $1;

-- name: GetUserJobStats :one
SELECT
    COUNT(*)::int AS total,
    COUNT(*) FILTER (WHERE j."IsApplied" = true)::int AS applied,
    COUNT(*) FILTER (WHERE j."IsApplied" = false)::int AS skipped
FROM "Jobs" j
WHERE EXISTS (
    SELECT 1 FROM "UserSearchQueries" usq
    JOIN "SearchQueries" sq ON sq."Id" = usq."SearchQueryId"
    CROSS JOIN LATERAL unnest(sq."Keywords") AS keyword
    WHERE usq."UserId" = $1
    AND j."Title" ILIKE '%' || keyword || '%'
);

-- name: GetPrevMonthJobCount :one
SELECT COUNT(*)::int AS count
FROM "Jobs" j
WHERE EXISTS (
    SELECT 1 FROM "UserSearchQueries" usq
    JOIN "SearchQueries" sq ON sq."Id" = usq."SearchQueryId"
    CROSS JOIN LATERAL unnest(sq."Keywords") AS keyword
    WHERE usq."UserId" = $1
    AND j."Title" ILIKE '%' || keyword || '%'
)
AND j."CreatedAt" >= date_trunc('month', CURRENT_DATE - INTERVAL '1 month')
AND j."CreatedAt" < date_trunc('month', CURRENT_DATE);

-- name: GetApplicationsPerDay :many
SELECT j."CreatedAt"::date AS date, COUNT(*)::int AS count
FROM "Jobs" j
WHERE EXISTS (
    SELECT 1 FROM "UserSearchQueries" usq
    JOIN "SearchQueries" sq ON sq."Id" = usq."SearchQueryId"
    CROSS JOIN LATERAL unnest(sq."Keywords") AS keyword
    WHERE usq."UserId" = $1
    AND j."Title" ILIKE '%' || keyword || '%'
)
AND j."CreatedAt" >= CURRENT_DATE - INTERVAL '6 days'
GROUP BY j."CreatedAt"::date
ORDER BY j."CreatedAt"::date;

-- name: GetPlatformDistribution :many
SELECT j."Platform" AS platform, COUNT(*)::int AS count
FROM "Jobs" j
WHERE EXISTS (
    SELECT 1 FROM "UserSearchQueries" usq
    JOIN "SearchQueries" sq ON sq."Id" = usq."SearchQueryId"
    CROSS JOIN LATERAL unnest(sq."Keywords") AS keyword
    WHERE usq."UserId" = $1
    AND j."Title" ILIKE '%' || keyword || '%'
)
GROUP BY j."Platform"
ORDER BY COUNT(*) DESC;

-- name: CreatePasswordResetToken :exec
INSERT INTO "PasswordResetTokens" ("Email", "TokenHash", "ExpiresAt")
VALUES ($1, $2, $3);

-- name: GetPasswordResetTokenByHash :one
SELECT "Id", "Email", "TokenHash", "ExpiresAt", "Used", "CreatedAt"
FROM "PasswordResetTokens"
WHERE "TokenHash" = $1 AND "Used" = false AND "ExpiresAt" > now()
LIMIT 1;

-- name: MarkResetTokenAsUsed :exec
UPDATE "PasswordResetTokens" SET "Used" = true WHERE "Id" = $1;

-- name: UpdateUserPasswordByEmail :exec
UPDATE "AspNetUsers" SET "PasswordHash" = $2 WHERE "Email" = $1;

-- name: CreateEmailConfirmationToken :exec
INSERT INTO "EmailConfirmationTokens" ("Email", "TokenHash", "ExpiresAt")
VALUES ($1, $2, $3);

-- name: GetEmailConfirmationTokenByHash :one
SELECT "Id", "Email", "TokenHash", "ExpiresAt", "Used", "CreatedAt"
FROM "EmailConfirmationTokens"
WHERE "TokenHash" = $1
LIMIT 1;

-- name: MarkEmailConfirmationTokenAsUsed :exec
UPDATE "EmailConfirmationTokens" SET "Used" = true WHERE "Id" = $1;

-- name: ConfirmUserEmailByEmail :exec
UPDATE "AspNetUsers" SET "EmailConfirmed" = true WHERE "Email" = $1;

-- name: CreateApplication :exec
INSERT INTO "Applications" ("UserId", "JobId", "Status", "Obs", "Platform", "CreatedBy", "CreatedAt", "LastModifiedBy", "LastModifiedAt")
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: CreateQuestion :exec
INSERT INTO "Questions" ("UserId", "JobId", "Question", "Type", "Options", "Answer", "Active", "CreatedBy", "CreatedAt", "LastModifiedBy", "LastModifiedAt")
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11);

-- name: FindQuestionAnswer :many
SELECT "Question", 
    "Answer"
FROM "Questions"
WHERE "Question" = ANY(sqlc.arg(questions)::text[]);

-- name: GetUserQuestions :many
SELECT q."Question",
    q."Answer",
    j."Title"
FROM "Questions" AS q
LEFT JOIN "Jobs" AS j ON j."Id" = q."JobId"
WHERE "UserId" = $1 AND q."Active" = true;

-- name: GetQuestionById :one
SELECT q."Question",
    q."Answer",
    q."UserId"
FROM "Questions" AS q
WHERE "Id" = $1 AND q."Active" = true;

-- name: UpdateQuestionAnswer :exec
UPDATE "Questions" SET "Answer" = $2 WHERE "Id" = $1;

-- name: GetApplicationsWithQuestions :many
SELECT
    a."Id",
    j."Title",
    j."Company",
    a."Platform",
    a."Status",
    a."CreatedAt",
    COUNT(q."Id")::int AS "QuestionsCount",
    COALESCE(
        json_agg(
            CASE WHEN q."Id" IS NOT NULL THEN
                json_build_object(
                    'id', q."Id",
                    'question', q."Question",
                    'answer', q."Answer",
                    'type', q."Type",
                    'options', q."Options"
                )
            END
        ) FILTER (WHERE q."Id" IS NOT NULL),
        '[]'::json
    ) AS "Questions"
FROM "Applications" AS a
LEFT JOIN "Jobs" AS j ON j."Id" = a."JobId"
LEFT JOIN "Questions" AS q ON q."JobId" = a."JobId" AND q."UserId" = a."UserId" AND q."Active" = true
WHERE a."UserId" = $1 AND a."Status" != 'closed'
GROUP BY a."Id", j."Title", j."Company", a."Platform", a."Status", a."CreatedAt"
ORDER BY a."CreatedAt" DESC;

-- name: CreateApplicationRate :exec
INSERT INTO "ApplicationEvaluations" ("UserId", "ApplicationId", "Liked", "Feedback", "Active", "CreatedBy", "CreatedAt", "LastModifiedBy", "LastModifiedAt")
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9);

-- name: CreateUserSearchQuery :exec
INSERT INTO "UserSearchQueries" ("UserId", "SearchQueryId", "CreatedAt")
VALUES ($1, $2, $3);

-- name: UpdateUserSearchQuery :exec
UPDATE "UserSearchQueries" SET "SearchQueryId" = $2
WHERE "UserId" = $1;

-- name: CreateSearchQuery :one
INSERT INTO "SearchQueries" ("Query", "Keywords", "NormalizedHash", "Area", "Levels", "Active", "SearchQueryEmbedding", "CreatedBy", "CreatedAt", "LastModifiedBy", "LastModifiedAt")
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11) RETURNING "Id";

-- name: UpdateSearchQuery :exec
UPDATE "SearchQueries" SET "Query" = $1, "Keywords" = $2, "NormalizedHash" = $3, "Levels" = $4, "SearchQueryEmbedding" = $5, "LastModifiedBy" = $6, "LastModifiedAt" = $7
FROM "UserSearchQueries" AS usq
WHERE usq."UserId" = $8 AND usq."SearchQueryId" = "SearchQueries"."Id";

-- name: ExistsSearchQueryByUserId :one
SELECT EXISTS (
    SELECT 1
    FROM "UserSearchQueries"
    WHERE "UserId" = $1
) AS "exists";

-- name: GetSearchQueryIdByUserId :one
SELECT "SearchQueryId" FROM "UserSearchQueries"
WHERE "UserId" = $1;

-- name: ExistsSearchQueryByAnotherUser :one
SELECT EXISTS (
    SELECT 1
    FROM "UserSearchQueries"
    WHERE "SearchQueryId" = $1
    AND "UserId" != $2
) AS "exists";

-- name: GetSearchQueryByUserId :one
SELECT sq."Id", sq."Query", sq."Keywords", sq."NormalizedHash", sq."Levels"
FROM "SearchQueries" AS sq
LEFT JOIN "UserSearchQueries" AS usq ON usq."SearchQueryId" = sq."Id"
WHERE usq."UserId" = $1;

-- name: GetScrapperLogs :many
SELECT "Id", "Query", "Platform", "ExecutedAt", "Status", "Obs", "SavedJobsCount"
FROM "ScraperLogs"
ORDER BY "ExecutedAt" DESC;

-- name: GetSearchQueries :many
SELECT
    sq."Id",
    sq."Query",
    sq."Keywords",
    sq."NormalizedHash",
    sq."Levels",
    COALESCE(sl."Executions", 0) AS "Executions",
    sl."LastExecutedAt"
FROM "SearchQueries" sq
LEFT JOIN (
    SELECT
        "SearchQueryId",
        COUNT(*) AS "Executions",
        MAX("ExecutedAt") AS "LastExecutedAt"
    FROM "ScraperLogs"
    GROUP BY "SearchQueryId"
) sl
    ON sl."SearchQueryId" = sq."Id"
ORDER BY sl."LastExecutedAt" DESC NULLS LAST;

-- name: GetSearchQueryScrapperLogs :many
SELECT "Id", "Query", "Platform", "ExecutedAt", "Status", "Obs", "SavedJobsCount", "ExecutionId"
FROM "ScraperLogs"
WHERE "SearchQueryId" = $1;

-- name: GetExecutionJobs :many
SELECT j."Id", j."Title", j."Url", j."Platform", j."Company"
FROM "Jobs" j
INNER JOIN "ScraperLogs" sl ON sl."ExecutionId" = j."ExecutionId"
WHERE j."ExecutionId" = $1;

-- name: CreateRole :exec
INSERT INTO "Roles" ("Name", "Active", "CreatedBy", "CreatedAt", "LastModifiedBy", "LastModifiedAt")
VALUES ($1, $2, $3, $4, $5, $6);

-- name: UpdateRole :exec
UPDATE "Roles"
SET "Name" = $1, "Active" = $2, "LastModifiedBy" = $3, "LastModifiedAt" = $4
WHERE "Id" = $5;

-- name: GetRoles :many
SELECT "Id", "Name", "Active", "CreatedBy", "CreatedAt", "LastModifiedBy", "LastModifiedAt"
FROM "Roles";

-- name: ExistsRoleByName :one
SELECT EXISTS (
    SELECT 1
    FROM "Roles"
    WHERE "Name" = $1 AND (
        sqlc.narg('id')::uuid IS NULL
        OR "Id" != sqlc.narg('id')::uuid
    )
) AS "exists";

-- name: ExistsRoleById :one
SELECT EXISTS (
    SELECT 1
    FROM "Roles"
    WHERE "Id" = $1
) AS "exists";

-- name: GetRoleByName :one
SELECT "Id", "Name", "Active", "CreatedBy", "CreatedAt", "LastModifiedBy", "LastModifiedAt"
FROM "Roles"
WHERE "Name" = $1;

-- name: GetRoleById :one
SELECT "Id", "Name", "Active", "CreatedBy", "CreatedAt", "LastModifiedBy", "LastModifiedAt"
FROM "Roles"
WHERE "Id" = $1;

-- name: DeactivateRole :exec
UPDATE "Roles"
SET "Active" = false, "LastModifiedBy" = $2, "LastModifiedAt" = $3
WHERE "Id" = $1;

-- name: AssignRoleToUser :exec
INSERT INTO "UserRoles" ("UserId", "RoleId")
VALUES ($1, $2)
ON CONFLICT ("UserId", "RoleId") DO NOTHING;

-- name: RemoveRoleFromUser :exec
DELETE FROM "UserRoles"
WHERE "UserId" = $1 AND "RoleId" = $2;

-- name: ExistsUploadedCv :one
SELECT EXISTS(
    SELECT 1 
    FROM "UserCvs" 
    WHERE "UserId" = $1
) AS "exists";

-- name: CreateSubscription :exec
INSERT INTO "Subscriptions" ("Id", "UserId", "PlanId", "StripeCustomer_id", "StripeSubscription_id", "StripeCheckoutSession_id", "StripePrice_id", "Status", "CurrentPeriodStart", "CurrentPeriodEnd", "CancelAtPeriodEnd", "CanceledAt", "CreatedAt", "UpdatedAt")
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12, $13, $14);

-- name: UpdateSubscription :exec
UPDATE "Subscriptions"
SET "UserId" = $2, "PlanId" = $3, "StripeCustomer_id" = $4, "StripeSubscription_id" = $5, "StripeCheckoutSession_id" = $6, "StripePrice_id" = $7, "Status" = $8, "CurrentPeriodStart" = $9, "CurrentPeriodEnd" = $10, "CancelAtPeriodEnd" = $11, "CanceledAt" = $12, "UpdatedAt" = $13
WHERE "Id" = $1;

-- name: UpsertSubscription :one
INSERT INTO "Subscriptions" (
  "UserId", "PlanId", "StripeCustomer_id", "StripeSubscription_id",
  "StripeCheckoutSession_id", "StripePrice_id", "Status",
  "CurrentPeriodStart", "CurrentPeriodEnd", "CancelAtPeriodEnd",
  "CanceledAt", "CreatedAt", "UpdatedAt"
)
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, NOW(), $12)
ON CONFLICT ("StripeSubscription_id") DO UPDATE SET
  "UserId" = EXCLUDED."UserId",
  "PlanId" = EXCLUDED."PlanId",
  "StripeCustomer_id" = EXCLUDED."StripeCustomer_id",
  "StripeCheckoutSession_id" = COALESCE(EXCLUDED."StripeCheckoutSession_id", "Subscriptions"."StripeCheckoutSession_id"),
  "StripePrice_id" = COALESCE(EXCLUDED."StripePrice_id", "Subscriptions"."StripePrice_id"),
  "Status" = EXCLUDED."Status",
  "CurrentPeriodStart" = COALESCE(EXCLUDED."CurrentPeriodStart", "Subscriptions"."CurrentPeriodStart"),
  "CurrentPeriodEnd" = COALESCE(EXCLUDED."CurrentPeriodEnd", "Subscriptions"."CurrentPeriodEnd"),
  "CancelAtPeriodEnd" = EXCLUDED."CancelAtPeriodEnd",
  "CanceledAt" = COALESCE(EXCLUDED."CanceledAt", "Subscriptions"."CanceledAt"),
  "UpdatedAt" = EXCLUDED."UpdatedAt"
RETURNING "Id";

-- name: SetSubscriptionCheckoutSession :execrows
UPDATE "Subscriptions"
SET "StripeCheckoutSession_id" = $2,
    "StripeCustomer_id" = CASE WHEN sqlc.narg(customer_id)::text IS NOT NULL THEN sqlc.narg(customer_id)::text ELSE "StripeCustomer_id" END,
    "UpdatedAt" = NOW()
WHERE "StripeSubscription_id" = $1;

-- name: InsertSubscriptionFromCheckout :execrows
INSERT INTO "Subscriptions" (
  "UserId", "PlanId", "StripeCustomer_id", "StripeSubscription_id",
  "StripeCheckoutSession_id", "Status", "CancelAtPeriodEnd", "CreatedAt", "UpdatedAt"
)
VALUES ($1, $2, $3, $4, $5, 'incomplete', FALSE, NOW(), NOW())
ON CONFLICT ("StripeSubscription_id") DO NOTHING;

-- name: GetSubscriptionByUserId :one
SELECT "Id", "UserId", "PlanId", "StripeCustomer_id", "StripeSubscription_id", "StripeCheckoutSession_id", "StripePrice_id", "Status", "CurrentPeriodStart", "CurrentPeriodEnd", "CancelAtPeriodEnd", "CanceledAt", "CreatedAt", "UpdatedAt"
FROM "Subscriptions"
WHERE "UserId" = $1
ORDER BY "CreatedAt" DESC, "UpdatedAt" DESC
LIMIT 1;

-- name: GetSubscriptionById :one
SELECT s."Id", s."UserId", u."Email" AS "UserEmail", s."PlanId", s."StripeCustomer_id", s."StripeSubscription_id", s."StripeCheckoutSession_id", s."StripePrice_id", s."Status", s."CurrentPeriodStart", s."CurrentPeriodEnd", s."CancelAtPeriodEnd", s."CanceledAt", s."CreatedAt", s."UpdatedAt", p."Name" AS "PlanName", r."Name" AS "PlanRoleName"
FROM "Subscriptions" s
LEFT JOIN "Plans" p ON p."Id" = s."PlanId"
LEFT JOIN "Roles" r ON r."Id" = p."RoleId"
LEFT JOIN "AspNetUsers" u ON u."Id" = s."UserId"
WHERE s."Id" = $1;

-- name: GetSubscriptionByStripeSubscriptionId :one
SELECT "Id", "UserId", "PlanId", "StripeCustomer_id", "StripeSubscription_id", "StripeCheckoutSession_id", "StripePrice_id", "Status", "CurrentPeriodStart", "CurrentPeriodEnd", "CancelAtPeriodEnd", "CanceledAt", "CreatedAt", "UpdatedAt"
FROM "Subscriptions"
WHERE "StripeSubscription_id" = $1;

-- name: UpsertStripeCustomer :exec
INSERT INTO "StripeCustomers" ("UserId", "StripeCustomerId", "CreatedAt", "UpdatedAt")
VALUES ($1, $2, NOW(), NOW())
ON CONFLICT ("UserId") DO UPDATE SET
  "StripeCustomerId" = EXCLUDED."StripeCustomerId",
  "UpdatedAt" = NOW();

-- name: GetStripeCustomerByUserId :one
SELECT "UserId", "StripeCustomerId", "CreatedAt", "UpdatedAt"
FROM "StripeCustomers"
WHERE "UserId" = $1;

-- name: GetUserIdByStripeCustomerId :one
SELECT "UserId"
FROM "StripeCustomers"
WHERE "StripeCustomerId" = $1;

-- name: TryInsertWebhookEvent :one
INSERT INTO "StripeWebhookEvents" ("Id", "Type", "ProcessedAt")
VALUES ($1, $2, NOW())
ON CONFLICT ("Id") DO NOTHING
RETURNING "Id";

-- name: UpsertStripeInvoice :exec
INSERT INTO "StripeInvoices" (
  "StripeInvoiceId", "StripeSubscriptionId", "StripeCustomerId",
  "AmountPaid", "Currency", "Status", "PaidAt", "CreatedAt", "UpdatedAt"
)
VALUES ($1, $2, $3, $4, $5, $6, $7, NOW(), NOW())
ON CONFLICT ("StripeInvoiceId") DO UPDATE SET
  "StripeSubscriptionId" = COALESCE(EXCLUDED."StripeSubscriptionId", "StripeInvoices"."StripeSubscriptionId"),
  "StripeCustomerId" = COALESCE(EXCLUDED."StripeCustomerId", "StripeInvoices"."StripeCustomerId"),
  "AmountPaid" = COALESCE(EXCLUDED."AmountPaid", "StripeInvoices"."AmountPaid"),
  "Currency" = COALESCE(EXCLUDED."Currency", "StripeInvoices"."Currency"),
  "Status" = EXCLUDED."Status",
  "PaidAt" = COALESCE(EXCLUDED."PaidAt", "StripeInvoices"."PaidAt"),
  "UpdatedAt" = NOW();

-- name: GetInvoicesByStripeSubscriptionId :many
SELECT "StripeInvoiceId", "AmountPaid", "Currency", "Status", "PaidAt", "CreatedAt"
FROM "StripeInvoices"
WHERE "StripeSubscriptionId" = $1
ORDER BY "CreatedAt" DESC
LIMIT 20;

-- name: GetPlanRoleId :one
SELECT "RoleId"
FROM "Plans"
WHERE "Id" = $1;

-- name: CreatePlan :exec
INSERT INTO "Plans" ("Name", "Description", "Price", "StripePrice_id", "StripeProduct_id", "RoleId", "Active")
VALUES ($1, $2, $3, $4, $5, $6, $7);

-- name: UpdatePlan :exec
UPDATE "Plans"
SET "Name" = $2, "Description" = $3, "Price" = $4, "StripePrice_id" = $5, "UpdatedAt" = $6, "Active" = $7
WHERE "StripeProduct_id" = $1;

-- name: DeactivatePlan :exec
UPDATE "Plans"
SET "Active" = false, "UpdatedAt" = $2
WHERE "StripeProduct_id" = $1;

-- name: GetPlanByPriceId :one
SELECT "Id", "Name", "Description", "Price", "StripePrice_id", "StripeProduct_id", "Active", "CreatedAt", "UpdatedAt"
FROM "Plans"
WHERE "StripePrice_id" = $1;

-- name: GetPlanByStripeProductID :one
SELECT "Id", "Name", "Description", "Price", "StripePrice_id", "StripeProduct_id", "Active", "CreatedAt", "UpdatedAt"
FROM "Plans"
WHERE "StripeProduct_id" = $1;

-- name: GetPlanById :one
SELECT "Id", "Name", "Description", "Price", "StripePrice_id", "RoleId", "Active", "DailyCvLimit", "DailyApplicationLimit", "CreatedAt", "UpdatedAt"
FROM "Plans"
WHERE "Id" = $1;

-- name: GetPlans :many
SELECT "Id", "Name", "Description", "Price"
FROM "Plans"
WHERE "Active" = true
ORDER BY "Price" ASC;

-- name: ExistsPlanByProductId :one
SELECT EXISTS(
    SELECT 1
    FROM "Plans"
    WHERE "StripeProduct_id" = $1
) AS "exists";

-- name: GetRoleByPlan :one
SELECT r."Id"
FROM "Plans" p
JOIN "Roles" r ON r."Id" = p."RoleId"
WHERE p."StripePrice_id" = $1;

-- name: GetAllPlans :many
SELECT "Id", "Name", "Description", "Price", "StripePrice_id", "StripeProduct_id", "RoleId", "Active", "DailyCvLimit", "DailyApplicationLimit", "CreatedAt", "UpdatedAt"
FROM "Plans"
ORDER BY "CreatedAt" DESC;

-- name: UpdatePlanLimits :execrows
UPDATE "Plans"
SET "DailyCvLimit" = $2, "DailyApplicationLimit" = $3, "UpdatedAt" = now()
WHERE "Id" = $1;

-- name: CountUserGeneratedCvsSince :one
SELECT COUNT(*)::int FROM "GeneratedCvsNew" WHERE "UserId" = $1 AND "CreatedAt" >= $2;

-- name: CountUserApplicationsSince :one
SELECT COUNT(*)::int FROM "Applications" WHERE "UserId" = $1 AND "CreatedAt" >= $2;

-- name: GetSubscriptions :many
SELECT s."Id", u."Email" AS "UserEmail", s."PlanId", s."StripeCustomer_id", s."StripeSubscription_id", s."StripeCheckoutSession_id", s."StripePrice_id", s."Status", s."CurrentPeriodStart", s."CurrentPeriodEnd", s."CancelAtPeriodEnd", s."CanceledAt", s."CreatedAt", s."UpdatedAt", p."Name" AS "PlanName", r."Name" AS "PlanRoleName"
FROM "Subscriptions" s
LEFT JOIN "Plans" p ON p."Id" = s."PlanId"
LEFT JOIN "AspNetUsers" u ON u."Id" = s."UserId"
LEFT JOIN "Roles" r ON r."Id" = p."RoleId"
ORDER BY s."CreatedAt" DESC;

-- name: GetSubscriptionsByUserId :many
SELECT s."Id", u."Email" AS "UserEmail", s."PlanId", s."StripeCustomer_id", s."StripeSubscription_id", s."StripeCheckoutSession_id", s."StripePrice_id", s."Status", s."CurrentPeriodStart", s."CurrentPeriodEnd", s."CancelAtPeriodEnd", s."CanceledAt", s."CreatedAt", s."UpdatedAt", p."Name" AS "PlanName", r."Name" AS "PlanRoleName"
FROM "Subscriptions" s
LEFT JOIN "Plans" p ON p."Id" = s."PlanId"
LEFT JOIN "AspNetUsers" u ON u."Id" = s."UserId"
LEFT JOIN "Roles" r ON r."Id" = p."RoleId"
WHERE s."UserId" = $1
ORDER BY s."CreatedAt" DESC;

-- name: SaveCvAnalysis :one
INSERT INTO "CvAnalyses" ("UserId", "Score", "JobTitle", "Result", "Active", "CreatedBy", "CreatedAt", "LastModifiedBy", "LastModifiedAt")
VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9)
RETURNING "Id", "CreatedAt";

-- name: GetCvAnalysesByUser :many
SELECT "Id", "Score", "JobTitle", "Result", "CreatedAt"
FROM "CvAnalyses"
WHERE "UserId" = $1 AND "Active" = true
ORDER BY "CreatedAt" DESC
LIMIT 50;

-- name: GetCvAnalysisById :one
SELECT "Id", "UserId", "Score", "JobTitle", "Result", "CreatedAt"
FROM "CvAnalyses"
WHERE "Id" = $1 AND "UserId" = $2 AND "Active" = true;

-- name: CountUserCvAnalysesSince :one
SELECT COUNT(*)::int FROM "CvAnalyses" WHERE "UserId" = $1 AND "CreatedAt" >= $2;