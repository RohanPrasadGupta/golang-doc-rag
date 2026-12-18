# Golang Doc AI (golang-doc-rag + golang-doc-rag-frontend): Project Brief

This describes how the Document RAG and Resume ATS platform is built today, how the resume and JD evaluation runs step by step, what is broken or missing, and a list of upgrades to make next (RAG, LangChain, database design, retrieval and tracking). Auth and user access are left out on purpose.

> Written from a full read of both repositories on 24 Sep 2026. Backend: `golang-doc-rag` @ `64de78b`. Frontend: `golang-doc-rag-frontend` @ `8040320`. The same file is saved in both repositories.

---

## 0. Is this the same project as `golangproj`?

**No.** They are separate codebases by the same author, and they share only the idea of "score a resume against a JD with Claude".

| | `golangproj` | `golang-doc-rag` + `golang-doc-rag-frontend` |
|---|---|---|
| Purpose | Learning build: async job queue + S3 dashboard + chatbot, with an early **"Job Matching" prototype** | Portfolio product: **Document RAG + Resume ATS toolkit**, deployed (Netlify frontend, `golang-doc-ai.netlify.app`) |
| Repos | One repo (`gobackend/` + `front_end/`) | Two repos (backend and frontend) |
| HTTP | Gin | Chi (`go-chi/chi/v5`) + chi middleware |
| Database | MongoDB (Postgres in Compose but unused) | **PostgreSQL 17** via `pgx/v5` |
| Queue / async | Redis `LPUSH`/`BRPOP` + 5 workers with retries | In-process goroutine per upload (no queue, no retries) |
| Vectors / RAG | None | **Voyage AI** `voyage-4-lite` embeddings + **Pinecone** |
| PDF extraction | `ledongthuc/pdf` (Go library) | Poppler `pdftotext` (CLI, installed in Docker) |
| LLM access | Raw `net/http` to Anthropic, model from env | Official `anthropic-sdk-go`, model hard-coded `claude-haiku-4-5` |
| Resume ↔ JD | One free-text Claude call, result only `console.log`-ed | Three-step structured pipeline: resume ATS extraction → JD extraction → scoring, then cover letter and tailored LaTeX resume |
| Frontend | Next.js 16 + MUI | **Vite 7 + React 19 + TypeScript**, Tailwind 4, React Router 7, a little MUI |

**The short version:** `golang-doc-rag` is the more complete successor to the Job Matching page in `golangproj`. The Redis queue and retry machinery in `golangproj` is what `golang-doc-rag` is missing, and the upgrade section below borrows from it. The backend `.env` also still carries unused Mongo, Redis and mailer keys copied from `golangproj`.

---

## 1. What the product does

| Area | Frontend route | Backend routes |
|---|---|---|
| **Document RAG**: upload PDFs, ask questions (all docs or one doc) | `/` | `POST/GET/DELETE /documents`, `POST /ask` |
| **Resume Analyzer**: upload a resume, extract ATS keywords, score against a JD, cover letter, tailored LaTeX resume → PDF | `/resume-analyzer` | `/resumeAnalysis/upload`, `get/{id}`, `getAll`, `delete`, `score_jd`, `cover_letter`, `new_resume` |
| Health | – | `GET /`, `GET /health` |

---

## 2. Tech stack

### Backend (`golang-doc-rag`, Go 1.25.6)

| Concern | What is used | Where |
|---|---|---|
| HTTP | Chi v5, `middleware.Logger`, `Recoverer`, a 2-minute `Timeout`, and `go-chi/cors` (allows `localhost:5173` and the Netlify domain) | `internal/server/server.go` |
| Server | `http.Server` with a 30 s read timeout, 2 min write timeout and 60 s idle timeout. `PORT` defaults to 8080 | `cmd/server/main.go` |
| Upload guards | 10 MB cap (`MaxBytesReader` + `LimitReader`), an in-memory **per-IP rate limit of 10 uploads/min** (from `X-Forwarded-For`) | `server.go` |
| Config | `godotenv` (optional `.env`, host env vars in production) | `internal/config` |
| Metadata DB | PostgreSQL 17, `pgxpool`. Tables `documents` and `resume_analysis`, created by hand (no migrations) | `internal/database/postgressDB.go` |
| File storage | AWS S3: `documents/{uuid}`, `resume_analysis/{uuid}` | `internal/storage/s3.go` (`local.go` exists but is not wired in) |
| Text extraction | `pdftotext - -` over stdin/stdout | `internal/extract` |
| Chunking | Rune-based sliding window: **1000 runes, overlap 200** (step 800) | `internal/chunk` |
| Embeddings | Voyage REST `voyage-4-lite`, batches of 128, `input_type` document/query | `internal/embed` |
| Vector DB | Pinecone `go-pinecone/v3`. ID `{docId}-{i}`, metadata `{text, document_id}`, batches of 100, delete by filter | `internal/vectordb` |
| LLM | `anthropic-sdk-go` with a singleton client, model **`claude-haiku-4-5`** hard-coded, `max_tokens` 1024–4096 | `internal/claude/claudeQuery.go` |
| Prompts | 5 large system prompts: `ExtractionSystem`, `JDExtractionSystem`, `JDScoring`, `JOBCoverLetterSystem`, `NEWResumeLatexBuilder` | `internal/claude/claueSystem.go` |
| Concurrency | `errgroup` runs embedding ∥ extraction, and JD extraction ∥ DB read, in parallel | `server.go` |
| Deploy | Multi-stage Dockerfile (`golang:1.26` → `debian:bookworm-slim` + `poppler-utils`), Compose for Postgres | `Dockerfile`, `docker-compose.yml` |

### Frontend (`golang-doc-rag-frontend`)

| Concern | What is used |
|---|---|
| Build | Vite 7, TypeScript 5.9, React 19 |
| Routing | React Router 7 (`/`, `/resume-analyzer`) |
| Styling | Tailwind 4 design tokens ("Graphite & Navy", IBM Plex Sans), MUI Accordion, `lucide-react` icons |
| API layer | `src/api.ts` (typed fetch helpers + error mapping for 413/429), `src/types.ts` |
| Async handling | `src/lib/poll.ts`: `pollUntil` every 1.5 s, 2-minute timeout, abortable |
| Parsing LLM output | `lib/jdScore.ts` and `lib/coverLetter.ts` strip code fences, find `{…}`, and parse and normalize the model's JSON strings |
| LaTeX → PDF | `lib/latexPdf.ts` POSTs to **`latex.ytotech.com/builds/sync`** (a third-party service, `pdflatex`) and shows the result as a blob iframe with a download button |
| Layout | `WorkspaceShell`: two panes on desktop, a Library/Workspace tab switch on mobile |

### Data stores (as-is)

**Postgres `documents`**: `id TEXT PK, filename, s3_path, chunk_count, created_at`

**Postgres `resume_analysis`**: `id TEXT PK, filename, s3_path, chunk_count` plus 11 `TEXT[]` columns: `skills, experience_keywords, job_titles, project_keywords, education_keywords, certifications, domain_keywords, soft_skills, action_verbs, quantified_achievements, explicit_years_of_experience`. It has **no `created_at`** column.

**Pinecone**: one index and **one shared namespace** for both documents and resumes. Metadata is `{text, document_id}`.

**S3**: the raw uploaded files.

**Not stored anywhere**: extracted resume text, JD text, JD reports, scores, cover letters, generated LaTeX, token usage, or processing status and errors.

---

## 3. Resume + JD evaluation: current flow in detail

### 3.1 Big picture

```mermaid
sequenceDiagram
    participant U as User
    participant FE as React /resume-analyzer
    participant API as Go (Chi)
    participant BG as Background goroutine
    participant V as Voyage
    participant C as Claude Haiku 4.5
    participant P as Pinecone
    participant S3 as S3
    participant PG as Postgres

    U->>FE: drop resume (.pdf/.doc/.docx ≤10MB)
    FE->>API: POST /resumeAnalysis/upload (multipart "file")
    API->>API: rate limit, size limit, uuid
    API-->>FE: 202 {ID, File, Size}
    API->>BG: go processResumeUpload()
    BG->>BG: pdftotext → text → chunks(1000/200)
    par
        BG->>V: embed chunks (document)
    and
        BG->>C: ExtractionSystem(full text) → ATS JSON
    end
    BG->>P: upsert vectors {id}-{i}
    BG->>S3: put resume_analysis/{id}
    BG->>PG: INSERT resume_analysis (11 arrays)
    Note over BG: on failure: log + best-effort rollback of S3/Pinecone
    loop every 1.5s, up to 2 min
        FE->>API: GET /resumeAnalysis/get/{id}
    end
    API-->>FE: Analysis (11 keyword arrays)

    U->>FE: paste JD (≥20 chars) → Score
    FE->>API: POST /resumeAnalysis/score_jd {id, content}
    par
        API->>C: JDExtractionSystem(JD) → jdReport JSON (~35 fields)
    and
        API->>PG: GetResumeAnalysis(id)
    end
    API->>C: JDScoring(resume JSON + jdReport) → score JSON
    API-->>FE: {jdReport: string, JDScoring: string}
    FE->>FE: parse strings → ScoreRing + accordions

    U->>FE: Generate cover letter (once per score)
    FE->>API: POST /cover_letter {id, job_description}
    API->>C: JOBCoverLetterSystem(resume JSON + raw JD)
    API-->>FE: CoverLetter JSON string {cover_letter, warning}

    U->>FE: Update Resume (pick missing skills + extras + notes)
    FE->>API: POST /new_resume {id, userUpdates, job_description}
    API->>C: NEWResumeLatexBuilder(resume JSON + updates + raw JD)
    API-->>FE: ResumeLatexCode
    FE->>FE: editable LaTeX → latex.ytotech.com → PDF preview/download
```

### 3.2 Step by step

**A. Resume upload (`POST /resumeAnalysis/upload`)**
1. The frontend's `UploadZone` accepts `.pdf/.doc/.docx` and checks the 10 MB limit on the client.
2. The backend applies the rate limiter, `MaxBytesReader(10MB)`, reads the whole file, generates a UUID, **returns 202 immediately**, and hands the work to a detached goroutine with a 5-minute context.
3. The goroutine does the following:
   - `pdftotext` turns the file into plain text.
   - `SplitText(text, 1000, 200)` splits it into chunks.
   - **In parallel:** Voyage embeds all chunks, and Claude runs `ExtractionSystem` over the **full resume text** to produce 11 keyword arrays. The prompt says to use explicit information only, deduplicate, exclude personal info, and return JSON only. `cleanJSONResponse` strips any code fences.
   - It `json.Unmarshal`s the result into `ResumeAnalysis`.
   - Pinecone upsert → S3 put → Postgres insert. If a later step fails, it rolls back the earlier writes on a best-effort basis.
4. The frontend `waitForResumeAnalysis` polls `GET /resumeAnalysis/get/{id}`. Any error or empty analysis counts as "not ready". It gives up after 2 minutes.

**B. JD scoring (`POST /resumeAnalysis/score_jd`)**
1. The frontend requires a selected resume and at least 20 characters of JD.
2. The backend validates `id` and `content`, then runs two tasks in parallel with `errgroup`:
   - `QueryJDExtraction(JD)` with `JDExtractionSystem`, which pulls about 35 fields (required/preferred skills, tech buckets, years, responsibilities, must-haves, deal breakers, ATS keywords, summary, …) and classifies requirement importance from the wording.
   - `GetResumeAnalysis(id)` from Postgres.
3. `QueryJDScoring(resumeJSON, jdReport)` uses the `JDScoring` prompt, which returns `{overall_score 0–100, matched_skills, missing_skills, matched_requirements, gaps, summary}`. It treats synonyms as matches (Go = Golang, Postgres = PostgreSQL) and weights required skills more.
4. The response returns `jdReport` and `JDScoring` as **raw strings**. `lib/jdScore.ts` parses them, and the UI shows a color-coded `ScoreRing` (75+ green, 60+ yellow, 40+ orange, otherwise red) with Match and JD-report accordions.
5. Nothing is saved.

**C. Cover letter (`POST /resumeAnalysis/cover_letter`)**
- It sends the resume keyword JSON and the **raw JD** (not the parsed report, and not the score).
- The prompt asks for 250–400 words, honest, no fabrication, and a separate warning with `eligibility_risk` low/medium/high.
- The frontend allows it **once per score session**. Nothing is saved.

**D. Tailored resume (`POST /resumeAnalysis/new_resume`)**
- It sends the resume keyword JSON, `userUpdates {selected_missing_skills, additional_skills, additional_information}` and the raw JD.
- The prompt limits newly added skills to the Skills section with no fake experience bullets, and asks for a compilable single-column LaTeX file.
- The frontend puts the LaTeX in an editable textarea, compiles it with the third-party service, previews it and downloads it. It also runs once per score session, and nothing is saved.

**E. Document RAG (for reference)**
- `POST /documents` runs the same ingest without the Claude extraction.
- `POST /ask` embeds the question (as a query), gets the top 5 Pinecone matches (optionally filtered by `document_id`), keeps those with a **score ≥ 0.3**, and asks Claude Haiku to answer **only from the retrieved context**. It is stateless, so there is no chat memory on the server.

---

## 4. Issues found (fix before or during upgrades)

| # | Sev | Where | Issue |
|---|---|---|---|
| 1 | 🔴 | FE ↔ BE | **The frontend accepts `.doc/.docx`, but the backend only runs `pdftotext`.** Word uploads fail silently in the goroutine, and the user watches a 2-minute poll time out |
| 2 | 🔴 | BE | **There is no processing status.** Background failures are only `log.Printf`-ed, so the frontend cannot tell "still processing" from "failed". Pod restarts lose in-flight work, and there are no retries |
| 3 | 🔴 | BE | **The tailored resume is built only from keyword arrays.** Company names, dates, bullet text, contact details and project descriptions were never stored, so the LaTeX output loses real content. The prompt even has to say "omit company names if not provided" |
| 4 | 🟠 | BE | **Resume vectors are embedded and upserted but never used** in scoring, cover letters or resume generation. They also share the Pinecone namespace with documents, so `/ask` with no `document_id` can retrieve resume chunks |
| 5 | 🟠 | BE | Scores, JD reports, cover letters and LaTeX are **not persisted**, so there is no history, no comparisons and no re-open |
| 6 | 🟠 | BE | LLM outputs are free-form strings "prompted to be JSON". The backend doesn't validate them, so the frontend needs defensive fence-stripping parsers. `JDExtractionSystem` shows its JSON template with curly quotes (`“ ”`), which invites malformed output |
| 7 | 🟠 | BE | Scoring is a single LLM judgment, so the same inputs can produce different scores between runs, and no evidence is cited |
| 8 | 🟡 | BE | `resume_analysis` has no `created_at`, and `getAll` sorts by `id DESC` (a random UUID), so the list order is effectively random |
| 9 | 🟡 | BE | The client sends `s3_path` on delete, and the server trusts it. Deletes run in the order S3 → PG → Pinecone with no compensation if a later step fails |
| 10 | 🟡 | BE | The model is hard-coded in 6 places. There is no temperature control, prompt version or token/cost logging |
| 11 | 🟡 | BE | Tables are created by hand from the README, with no migrations. `internal/models/resume.go` duplicates `database.ResumeAnalysis` |
| 12 | 🟡 | BE | The rate limiter is in-memory per instance and trusts `X-Forwarded-For` |
| 13 | 🟡 | FE | Resume content is sent to a **third-party LaTeX service** (`latex.ytotech.com`), which is a privacy and availability dependency |
| 14 | 🟡 | FE | Cover letter and resume generation are "one per score session" with no saved history. Reloading the page loses everything |
| 15 | 🟡 | FE | `AGENTS.md` / `CLAUDE.md` contain leftover **Next.js** rules, and `next-env.d.ts` is left over too, although the app is Vite |
| 16 | ⚪ | Docs | The backend README says upload returns `200` with `Path`, but it actually returns `202` without `Path` |

---

## 5. Proposed upgrades

These are grouped by theme and ordered roughly by value. No auth or user-access items are included.

### 5.1 Tracked async pipeline (borrow from `golangproj`)

- Replace the bare `go process…()` with a **durable job queue**: Redis `LPUSH`/`BRPOP` exactly as in `golangproj`, or a Postgres-native queue (`SELECT … FOR UPDATE SKIP LOCKED`, or River/Asynq) so no extra infrastructure is needed.
- Add explicit **stage statuses** on every resume and document:
  `queued → extracting → chunking → embedding → extracting_profile → indexing → storing → ready` | `failed (error_stage, error_message)`
- **Per-stage retries** with backoff, idempotent steps (skip what already succeeded), and a dead-letter list plus a "retry" button.
- Add `GET /resumeAnalysis/status/{id}` (or SSE). The frontend polls that instead of guessing from `get/{id}` errors, and shows a stepper with the real failure reason.

### 5.2 Store the full resume, not only keywords

- Save `raw_text`, `page_count`, `file_hash (sha256)` and `mime_type`, which also enables **dedup** (same file → reuse the analysis).
- Add a **structured resume parse** alongside the keyword arrays: `{contact, summary, experiences[{title, company, location, start, end, bullets[]}], projects[{name, tech[], bullets[], links}], education[], certifications[], skills_by_category}`.
- Feed `new_resume` and `cover_letter` from this structured profile. This fixes issue 3, so the generated resume keeps real companies, dates and bullets.
- **DOCX/TXT support:** convert DOCX through `pandoc` or `docx2txt` in the Docker image, or block `.doc/.docx` on the frontend until supported. Add an **OCR fallback** (AWS Textract or Tesseract) when `pdftotext` returns empty text.

### 5.3 Structured, validated LLM output

- Use Claude **tool use / JSON-schema outputs** for extraction, JD parsing, scoring and the cover letter. The backend then returns real JSON objects rather than strings, and the frontend parsers become simple.
- Validate on the server (Go structs + `validator`), and on a schema failure retry once with an error hint.
- Use straight-quote JSON templates in the prompts, and set `temperature: 0` for extraction and scoring.
- Put the model in an env var (`ANTHROPIC_MODEL_FAST` / `ANTHROPIC_MODEL_SMART`), for example Haiku for extraction and a stronger model for scoring and writing.

### 5.4 RAG for evidence-grounded scoring (use the vectors you already pay for)

**Indexing**
- Chunk resumes by **section and bullet** instead of fixed 1000-rune windows, with metadata `{resume_id, kind:"resume", section, company, role, date_range}`.
- Put resumes in their own **Pinecone namespace** (`resumes`), separate from `documents`, which fixes issue 4.

**Retrieval per JD**
1. Take `must_have_requirements`, `required_skills` and `preferred_skills` from the parsed JD as individual **requirement units**.
2. For each requirement, embed it as a query and search that resume's chunks. Make it **hybrid**: add sparse/BM25 through Pinecone sparse-dense, or Postgres `tsvector` if you move to pgvector.
3. Optionally **rerank** with the Voyage reranker (`rerank-2`/`rerank-2-lite`).
4. Ask Claude to grade each requirement as `met | partial | not_met` with a confidence and the **cited chunk IDs**.
5. Compute `overall_score` **deterministically** in Go: weighted (required > preferred > keywords), with a years-of-experience check and deal-breaker penalties. The result is stable, explainable and auditable.

**What this unlocks**
- "Why did I lose points?" with the exact resume evidence highlighted
- **Rank all resumes for one JD**, and **rank saved JDs for one resume**
- "Chat with my resume", reusing `/ask` scoped to the `resumes` namespace
- Similar-job search across every JD ever scored

**An option to simplify infrastructure:** replace Pinecone with **pgvector** in the Postgres you already run. That gives one store, SQL joins between vectors and metadata, transactional deletes and hybrid search in one query.

### 5.5 LangChain / LangGraph orchestration

| Option | Fit |
|---|---|
| **langchaingo** or **CloudWeGo Eino** (Go) | Stays in one language. Loaders, splitters, Voyage/Anthropic integrations, vector stores, chains |
| **Python sidecar with LangGraph** (FastAPI), called by the Go worker | Richest ecosystem: state graphs, checkpointing, LangSmith tracing and evaluators. Go stays the API, queue and storage layer |

A suggested **evaluation graph**, where every node writes its output and timing into the tracking tables:

`load_resume_profile ∥ parse_jd → normalize_skills → split_requirements → retrieve_evidence (per requirement, parallel) → grade_requirements → aggregate_score (deterministic) → gap_analysis → [optional] cover_letter → [optional] tailored_resume → [optional] latex_compile_check`

- Conditional edges: invalid JSON → repair node, empty text → OCR node, LaTeX compile error → fix-LaTeX node (feed the compiler log back to Claude).
- Extra agents: an **interview-prep** question generator for the gaps, a **bullet rewriter** that shows diffs per bullet, and a **learning-plan** generator for missing skills.

### 5.6 Database design for tracking everything

Keep S3 for raw files, add the tables below to Postgres, and manage them with **migrations** (`golang-migrate` or `goose`, run on startup).

| Table | Key columns | Purpose |
|---|---|---|
| `resumes` (evolve `resume_analysis`) | `id, filename, s3_key, file_hash UNIQUE, mime_type, size_bytes, page_count, raw_text, profile_json jsonb, keywords_json jsonb (the 11 arrays), status, current_stage, error_stage, error_message, prompt_version, model, created_at, updated_at` | One row per resume, with its status |
| `resume_chunks` | `id, resume_id, section, chunk_index, content, vector_id, token_count` (+ `embedding vector` if using pgvector) | Traceable RAG chunks |
| `job_descriptions` | `id, text_hash UNIQUE, raw_text, report_json jsonb, job_title, company_name, location, work_mode, seniority, source_url, created_at` | Parse a JD once and reuse it |
| `jd_requirements` | `id, jd_id, text, category, importance (required/preferred), skill_canonical` | Per-requirement retrieval and grading |
| `skills`, `skill_aliases` | `canonical_name, category` / `alias → skill_id` | Normalization: Go = Golang, k8s = Kubernetes |
| `evaluations` | `id, resume_id, jd_id, status, overall_score, score_breakdown jsonb, matched_skills text[], missing_skills text[], gaps jsonb, summary, prompt_version, model, duration_ms, created_at` | **Every score run, kept as history** |
| `evaluation_requirements` | `evaluation_id, requirement_id, verdict, confidence, evidence_chunk_ids text[], reasoning` | Explainable scoring |
| `generated_artifacts` | `id, evaluation_id, type (cover_letter / latex_resume / pdf), content text, s3_key, warning_json, version, parent_id, created_at` | Keeps every cover letter and resume version. Compiled PDFs go to S3 |
| `pipeline_events` | `id, entity_type, entity_id, stage, status, message, payload jsonb, created_at` | Timeline and audit log for uploads and evaluations |
| `llm_calls` | `id, entity_type, entity_id, purpose, model, prompt_version, input_tokens, output_tokens, cache_read_tokens, latency_ms, cost_usd, status, error, created_at` | Cost and latency tracking |
| `prompt_versions` | `name, version, system_prompt, schema_json, is_active, created_at` | Move prompts out of `claueSystem.go` and version them |
| `feedback` | `evaluation_id, rating, corrected_score, comment` | Human signal for tuning |

**Indexes**: `evaluations(resume_id, jd_id, prompt_version)` (a cache key, so an identical request returns the stored result), `evaluations(created_at DESC)`, `resumes(status)`, `resumes(created_at DESC)`, GIN indexes on `jsonb` and `text[]` columns, and HNSW on the embeddings if you use pgvector.

### 5.7 New retrieval and history APIs

| Endpoint | Purpose |
|---|---|
| `GET /resumeAnalysis/status/{id}` | Stage, status, error |
| `GET /resumes?status=&q=&sort=created_at&page=` | Paginated, filterable library (fixes the random order) |
| `GET /resumes/{id}/profile`, `/chunks` | Structured profile and indexed chunks |
| `GET /resumes/{id}/file` | Presigned S3 URL for an in-app PDF preview |
| `POST /evaluations` → `202 {evaluation_id}` | Async scoring (replaces the synchronous `score_jd`) |
| `GET /evaluations/{id}` | Score, breakdown, per-requirement evidence |
| `GET /evaluations?resume_id=&jd_id=&min_score=` | History |
| `POST /evaluations/{id}/rerun` | Re-score with a new prompt or model and compare |
| `GET /evaluations/compare?ids=a,b` | Resume v1 vs v2, or JD A vs JD B |
| `GET/POST /evaluations/{id}/artifacts` | List or regenerate cover letters and LaTeX versions |
| `GET /jds`, `GET /jds/{id}` | Saved JD library |
| `POST /match/jd/{id}` / `POST /match/resume/{id}` | Many-to-many ranking |
| `GET /stats` | Average scores, most common missing skills, token spend over time |

### 5.8 Quality, evaluation and observability

- A **golden set** of about 30 resume/JD pairs with human scores. Run it in CI on every prompt change and track score MAE, skill precision/recall and JSON-valid rate.
- **Prompt caching** (Anthropic `cache_control`) on the large system prompts, and on the resume profile when one resume is scored against many JDs.
- **Result caching** keyed on `hash(resume) + hash(JD) + prompt_version + model`.
- **Tracing** with Langfuse or LangSmith, or your own `llm_calls` table plus a small admin dashboard.
- **Structured logs** (`slog`) with `request_id` and `entity_id`, and no raw resume text in logs.
- **Metrics** with Prometheus: uploads by status, stage durations, queue depth, Claude/Voyage/Pinecone error rates.
- **Health checks** that actually ping Postgres, Pinecone, Voyage and S3 in `/health` (a readiness probe).

### 5.9 Frontend upgrades

- A **processing stepper** driven by `/status` with real error messages, and a retry button
- A **History tab** per resume (every JD scored, with score trend), and a **Compare** view
- An **evidence view**: click a requirement to see the highlighted resume snippet (from the chunk citations)
- A **saved JD library** (paste once, reuse), with batch "score against 5 JDs"
- **Persistent artifacts**: reopen past cover letters and LaTeX versions, and show a diff between versions
- A **self-hosted LaTeX compile**: a backend endpoint with `tectonic` or `pdflatex` in the Docker image, so resume content stays in your own infrastructure
- Stop accepting `.doc/.docx` until the backend supports them (issue 1)
- Clean up the leftover Next.js files (`AGENTS.md`, `next-env.d.ts`)

### 5.10 Backend hygiene

- Split `server.go` (808 lines) into `handlers/`, `services/` and `repository/`, with typed request/response DTOs and one error-response helper
- Remove the duplicate `models/resume.go`, and look up `s3_path` from the database on delete instead of trusting the client
- Wire `storage/local.go` behind `STORAGE_BACKEND=local` for offline development (the env key already exists)
- Unit tests for chunking, score aggregation and JSON parsing. Integration tests with testcontainers (Postgres) and HTTP mocks for Voyage, Claude and Pinecone
- Remove the unused Mongo, Redis and mailer keys from `.env`, and add `.env.example` to the backend
- Update the README's upload response (202, no `Path`)

---

## 6. Suggested roadmap

| Phase | Scope |
|---|---|
| **1: Fix correctness** | DOCX mismatch, status column plus a `/status` endpoint, `created_at` + ordering, straight-quote prompts + schema-validated JSON, model in env, migrations |
| **2: Persist & track** | `resumes.raw_text` + `profile_json`, `job_descriptions`, `evaluations`, `generated_artifacts`, `pipeline_events`, `llm_calls`, history/compare APIs + UI |
| **3: Evidence-based scoring** | Separate resume namespace, section-aware chunks, per-requirement retrieval + rerank, deterministic weighted score, evidence UI |
| **4: Orchestrate & scale** | Durable queue with retries/DLQ, LangGraph (Python) or Eino/langchaingo pipeline, pgvector consolidation (optional), golden-set evals, tracing dashboard, self-hosted LaTeX |
