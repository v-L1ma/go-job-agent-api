-- =====================================================================
-- 002 — Deduplicação de jobs re-scrapeadas
--
-- PROBLEMA: a tabela "Jobs" não tem unicidade em ("Platform","PlataformJobId")
-- e o scraper externo (SCRAPPER_URL, serviço fora deste repo) insere a MESMA
-- vaga novamente a cada execução, com UUID novo. Isso polui a listagem
-- GET /jobs com vagas duplicadas.
--
-- ESTRATÉGIA (segura para FKs):
--   1) Identificar, por ("Platform","PlataformJobId"), a duplicata "mãe" que
--      será MANTIDA: a de maior "CreatedAt", com desempate por maior "Id".
--      (Maior CreatedAt = a cópia mais recente — embeddings/URL mais atuais.)
--   2) Para as duplicatas que serão REMOVIDAS, re-apontar as FKs dependentes
--      para a cópia mantida (JobEvaluations, Applications, Questions e
--      GeneratedCvsNew — esta última sem FK no schema.sql, mas com coluna
--      "JobId" que pode ter FK no banco vivo).
--      Observação sobre "ScraperLogs": a relação é INVERSA — "Jobs"
--      "ExecutionId" aponta PARA "ScraperLogs" (ScraperLogs é a "mãe"), então
--      deletar Jobs duplicadas não afeta ScraperLogs; nenhuma ação necessária.
--   3) DELETE das duplicatas já órfãs de dependências.
--
-- CAVEATS:
--   * Re-apontar FKs pode resultar em DUAS avaliações/candidaturas do mesmo
--     usuário para a mesma vaga (uma na cópia antiga, outra na nova). A tabela
--     "JobEvaluations" não tem unique em ("UserId","JobId"), então não há
--     violação; comportamento funcional continua correto (a vaga já aparece
--     como avaliada/candidatada). Se quiser evitar, troque os UPDATEs por
--     DELETE das dependentes da duplicata — decisão de produto.
--   * Questions."JobId" tem FK SEM ON DELETE CASCADE (NO ACTION) no schema —
--     por isso o re-apontamento (passo 2) é OBRIGATÓRIO: um DELETE direto
--     falharia com violação de FK.
--
-- Rode em transação: BEGIN; ... COMMIT;  (script abaixo já inclui BEGIN/COMMIT)
--
-- ANTES de rodar em produção, meça o volume:
--   SELECT COUNT(*) AS total, COUNT(DISTINCT ("Platform","PlataformJobId")) AS distinctas
--   FROM public."Jobs";
-- =====================================================================

BEGIN;

-- Passo 1+2 (em uma única instrução com CTEs data-modifying):
-- ranked/dupes usam window function para escolher a "mãe"; os UPDATEs rodam
-- no MESMO snapshot da instrução e só tocam tabelas diferentes de "Jobs",
-- então não há conflito de visibilidade com o DELETE final.

WITH ranked AS (
    -- Para cada ("Platform","PlataformJobId"), "keep_id" é o Id da cópia
    -- vencedora (maior CreatedAt, desempate maior Id). first_value com frame
    -- UNBOUNDED BOTH devolve o mesmo keep_id para todas as linhas da partição.
    SELECT
        j."Id" AS dup_id,
        first_value(j."Id") OVER (
            PARTITION BY j."Platform", j."PlataformJobId"
            ORDER BY j."CreatedAt" DESC, j."Id" DESC
            ROWS BETWEEN UNBOUNDED PRECEDING AND UNBOUNDED FOLLOWING
        ) AS keep_id
    FROM public."Jobs" j
),
dupes AS (
    -- Só as linhas que NÃO são a vencedora são duplicatas a remover.
    SELECT dup_id, keep_id
    FROM ranked
    WHERE dup_id <> keep_id
),
-- Re-aponta FKs das duplicatas para a cópia mantida (passo 2).
upd_job_evaluations AS (
    UPDATE public."JobEvaluations" je
    SET "JobId" = d.keep_id
    FROM dupes d
    WHERE je."JobId" = d.dup_id
    RETURNING je."Id"
),
upd_applications AS (
    UPDATE public."Applications" a
    SET "JobId" = d.keep_id
    FROM dupes d
    WHERE a."JobId" = d.dup_id
    RETURNING a."Id"
),
upd_questions AS (
    UPDATE public."Questions" q
    SET "JobId" = d.keep_id
    FROM dupes d
    WHERE q."JobId" = d.dup_id
    RETURNING q."Id"
),
upd_generated_cvs AS (
    UPDATE public."GeneratedCvsNew" g
    SET "JobId" = d.keep_id
    FROM dupes d
    WHERE g."JobId" = d.dup_id
    RETURNING g."Id"
)
-- Passo 3: remove as duplicatas (agora sem FKs apontando para elas).
DELETE FROM public."Jobs" j
USING dupes d
WHERE j."Id" = d.dup_id;

COMMIT;

-- =====================================================================
-- PREVENÇÃO FUTURA (fora deste repo — coordenar com o scraper ANTES):
--
-- Enquanto o scraper fizer INSERT direto da mesma vaga a cada execução, as
-- duplicatas voltam a acumular. A prevenção exige as DUAS mudanças abaixo:
--
--   1) Unique constraint no banco (depois de limpar as duplicatas acima):
--
--        CREATE UNIQUE INDEX CONCURRENTLY IF NOT EXISTS "UQ_Jobs_Platform_PlataformJobId"
--            ON public."Jobs" ("Platform", "PlataformJobId");
--
--      (CONCURRENTLY: fora de transação; não segura lock pesado.)
--
--   2) Upsert no INSERT do scraper, por exemplo:
--
--        INSERT INTO "Jobs" (...)
--        VALUES (...)
--        ON CONFLICT ("Platform", "PlataformJobId")
--        DO UPDATE SET "Title" = EXCLUDED."Title",
--                      "Description" = EXCLUDED."Description",
--                      ...;
--
-- A ordem importa: crie a unique index APÓS o cleanup e ATIVE o upsert no
-- scraper no MESMO deploy — se criar a unique index antes do scraper usar
-- ON CONFLICT, todo re-scrape da mesma vaga passará a falhar com erro de
-- violação de unicidade. Por isso o CREATE UNIQUE INDEX fica comentado aqui
-- e NÃO foi adicionado ao schema.sql.
-- =====================================================================
