-- relaydesk の E2E のテストデータ(e2e/seed/make-seed.sh で作った pg_dump の出力)
-- 作った日: 2026-12-23  6486d3d の上で、コミット前の make-seed の手順(a1a27ca でコミット)で作った
-- 作り直さないこと。新しい種類のデータは別のファイルとして、03-<内容>.sql 以降の番号で足す

--
-- PostgreSQL database dump
--

\restrict DYDWYYcUONe1cga2qApHTBtPjT0LmsFpiqbq7VzfKXep7ymojGMiPsQRxdnz47I

-- Dumped from database version 18.7
-- Dumped by pg_dump version 18.7

SET statement_timeout = 0;
SET lock_timeout = 0;
SET idle_in_transaction_session_timeout = 0;
SET transaction_timeout = 0;
SET client_encoding = 'UTF8';
SET standard_conforming_strings = on;
SELECT pg_catalog.set_config('search_path', '', false);
SET check_function_bodies = false;
SET xmloption = content;
SET client_min_messages = warning;
SET row_security = off;

SET default_tablespace = '';

SET default_table_access_method = heap;

--
-- Name: agent_push_claims; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.agent_push_claims (
    task_id uuid NOT NULL,
    run_id uuid NOT NULL
);


--
-- Name: agent_review_flows; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.agent_review_flows (
    id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    task_id uuid NOT NULL,
    trigger_run_id uuid NOT NULL,
    requester_id uuid NOT NULL,
    manual boolean DEFAULT false NOT NULL,
    implementer_id uuid,
    implementer_model text DEFAULT ''::text NOT NULL,
    implementer_effort text DEFAULT ''::text NOT NULL,
    reviewer_id uuid NOT NULL,
    reviewer_model text DEFAULT ''::text NOT NULL,
    reviewer_effort text DEFAULT ''::text NOT NULL,
    phase text NOT NULL,
    round bigint NOT NULL,
    run_id uuid,
    last_run_id uuid,
    since timestamp with time zone,
    end_reason text DEFAULT ''::text NOT NULL,
    prs jsonb NOT NULL,
    created_at timestamp with time zone
);


--
-- Name: agent_run_branches; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.agent_run_branches (
    run_id uuid NOT NULL,
    repository_id bigint NOT NULL,
    full_name text NOT NULL,
    name text NOT NULL,
    pull_request bigint DEFAULT 0 NOT NULL,
    expected_head text DEFAULT ''::text NOT NULL,
    head_moves bigint DEFAULT 0 NOT NULL,
    pushed_by_run boolean DEFAULT false NOT NULL
);


--
-- Name: agent_run_inputs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.agent_run_inputs (
    run_id uuid NOT NULL,
    seq bigint NOT NULL,
    author_id uuid NOT NULL,
    source text NOT NULL,
    body text NOT NULL,
    consumed_step bigint
);


--
-- Name: agent_run_pull_requests; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.agent_run_pull_requests (
    workspace_id uuid NOT NULL,
    repository_id bigint NOT NULL,
    number bigint NOT NULL,
    run_id uuid NOT NULL,
    task_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    full_name text NOT NULL,
    created_at timestamp with time zone
);


--
-- Name: agent_run_questions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.agent_run_questions (
    comment_id uuid NOT NULL,
    run_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    options jsonb NOT NULL,
    subtasks jsonb,
    approved_by uuid,
    approved_task_ids jsonb,
    created_at timestamp with time zone
);


--
-- Name: agent_run_reviews; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.agent_run_reviews (
    run_id uuid NOT NULL,
    repository_id bigint NOT NULL,
    number bigint NOT NULL,
    full_name text NOT NULL,
    sha text NOT NULL,
    github_review_id bigint NOT NULL,
    summary text NOT NULL,
    findings jsonb NOT NULL,
    created_at timestamp with time zone
);


--
-- Name: agent_run_steps; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.agent_run_steps (
    run_id uuid NOT NULL,
    seq bigint NOT NULL,
    kind text NOT NULL,
    content jsonb NOT NULL,
    input_tokens bigint DEFAULT 0 NOT NULL,
    cache_write_tokens bigint DEFAULT 0 NOT NULL,
    cache_read_tokens bigint DEFAULT 0 NOT NULL,
    output_tokens bigint DEFAULT 0 NOT NULL,
    context_input_tokens bigint DEFAULT 0 NOT NULL,
    context_cache_write_tokens bigint DEFAULT 0 NOT NULL,
    context_cache_read_tokens bigint DEFAULT 0 NOT NULL,
    context_output_tokens bigint DEFAULT 0 NOT NULL,
    compacted boolean DEFAULT false NOT NULL,
    created_at timestamp with time zone
);


--
-- Name: agent_run_tool_results; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.agent_run_tool_results (
    run_id uuid NOT NULL,
    step_seq bigint NOT NULL,
    tool_use_id text NOT NULL,
    tool text NOT NULL,
    is_error boolean NOT NULL,
    content text NOT NULL,
    summary text NOT NULL,
    created_at timestamp with time zone
);


--
-- Name: agent_runs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.agent_runs (
    id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    project_id uuid NOT NULL,
    task_id uuid NOT NULL,
    agent_id uuid NOT NULL,
    requester_id uuid NOT NULL,
    model text NOT NULL,
    effort text DEFAULT 'high'::text NOT NULL,
    mode text DEFAULT 'edit'::text NOT NULL,
    state text NOT NULL,
    end_reason text DEFAULT ''::text NOT NULL,
    input_tokens bigint DEFAULT 0 NOT NULL,
    cache_write_tokens bigint DEFAULT 0 NOT NULL,
    cache_read_tokens bigint DEFAULT 0 NOT NULL,
    output_tokens bigint DEFAULT 0 NOT NULL,
    token_limit bigint NOT NULL,
    installation_id bigint DEFAULT 0 NOT NULL,
    sandbox_losses bigint DEFAULT 0 NOT NULL,
    created_at timestamp with time zone,
    started_at timestamp with time zone,
    ended_at timestamp with time zone,
    ci_wait_step_seq bigint DEFAULT 0 NOT NULL,
    ci_wait_tool_use_id text DEFAULT ''::text NOT NULL,
    ci_wait_repository_id bigint DEFAULT 0 NOT NULL,
    ci_wait_full_name text DEFAULT ''::text NOT NULL,
    ci_wait_sha text DEFAULT ''::text NOT NULL,
    ci_wait_pull_request bigint DEFAULT 0 NOT NULL,
    ci_wait_since timestamp with time zone,
    ci_failures bigint DEFAULT 0 NOT NULL,
    last_ci text DEFAULT ''::text NOT NULL,
    reply_wait_step_seq bigint DEFAULT 0 NOT NULL,
    reply_wait_tool_use_id text DEFAULT ''::text NOT NULL,
    reply_wait_comment_id uuid,
    reply_wait_since timestamp with time zone,
    waited_ms bigint DEFAULT 0 NOT NULL,
    review_flow_id uuid,
    automated boolean DEFAULT false NOT NULL
);


--
-- Name: agent_settings; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.agent_settings (
    workspace_id uuid NOT NULL,
    run_token_limit bigint NOT NULL,
    max_concurrent_runs bigint DEFAULT 2 NOT NULL,
    monthly_token_budget bigint DEFAULT 20000000 NOT NULL,
    reviewer_agent_id uuid,
    max_review_lines bigint DEFAULT 1000 NOT NULL
);


--
-- Name: agent_token_usage; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.agent_token_usage (
    workspace_id uuid NOT NULL,
    month date NOT NULL,
    weighted bigint DEFAULT 0 NOT NULL
);


--
-- Name: agents; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.agents (
    id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    name text NOT NULL,
    display_name text NOT NULL,
    model text NOT NULL,
    instructions text DEFAULT ''::text NOT NULL,
    effort text DEFAULT 'high'::text NOT NULL,
    created_at timestamp with time zone,
    updated_at timestamp with time zone
);


--
-- Name: attachments; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.attachments (
    id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    task_id uuid NOT NULL,
    uploader_kind text NOT NULL,
    uploader_id uuid NOT NULL,
    file_name text NOT NULL,
    content_type text NOT NULL,
    size bigint NOT NULL,
    created_at timestamp with time zone NOT NULL
);


--
-- Name: automation_requests; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.automation_requests (
    id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    kind text NOT NULL,
    pull_request_id uuid NOT NULL,
    head_sha text NOT NULL,
    failed_at timestamp with time zone NOT NULL,
    state text NOT NULL,
    reason text DEFAULT ''::text NOT NULL,
    next_attempt_at timestamp with time zone NOT NULL,
    created_at timestamp with time zone NOT NULL,
    finished_at timestamp with time zone,
    main_pending_since timestamp with time zone
);


--
-- Name: comments; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.comments (
    id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    task_id uuid NOT NULL,
    parent_id uuid,
    author_kind text,
    author_id uuid,
    rule_id uuid,
    body text NOT NULL,
    deleted boolean NOT NULL,
    edited_at timestamp with time zone,
    created_at timestamp with time zone,
    updated_at timestamp with time zone
);


--
-- Name: commit_checks; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.commit_checks (
    workspace_id uuid NOT NULL,
    repository_id bigint NOT NULL,
    sha text NOT NULL,
    key text NOT NULL,
    state text NOT NULL,
    updated_at timestamp with time zone NOT NULL
);


--
-- Name: data_migrations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.data_migrations (
    name text NOT NULL,
    applied_at timestamp with time zone NOT NULL
);


--
-- Name: github_app_intents; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.github_app_intents (
    id uuid NOT NULL,
    user_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    registration_id uuid NOT NULL,
    purpose text DEFAULT 'implementer'::text NOT NULL,
    state text NOT NULL,
    expires_at timestamp with time zone NOT NULL
);


--
-- Name: github_apps; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.github_apps (
    registration_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    purpose text DEFAULT 'implementer'::text NOT NULL,
    app_id bigint NOT NULL,
    slug text NOT NULL,
    name text NOT NULL,
    html_url text NOT NULL,
    client_id text NOT NULL,
    owner_id bigint NOT NULL,
    owner_login text NOT NULL,
    owner_type text NOT NULL,
    created_by uuid NOT NULL,
    created_at timestamp with time zone,
    secrets bytea NOT NULL
);


--
-- Name: github_comment_requests; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.github_comment_requests (
    pull_request_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    attempts bigint NOT NULL,
    next_attempt_at timestamp with time zone NOT NULL
);


--
-- Name: github_deliveries; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.github_deliveries (
    id text NOT NULL,
    registration_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    seq bigint NOT NULL,
    event text NOT NULL,
    payload bytea NOT NULL,
    attempts bigint NOT NULL,
    next_attempt_at timestamp with time zone NOT NULL,
    received_at timestamp with time zone NOT NULL,
    processed_at timestamp with time zone,
    failed_at timestamp with time zone
);


--
-- Name: github_deliveries_seq_seq; Type: SEQUENCE; Schema: public; Owner: -
--

CREATE SEQUENCE public.github_deliveries_seq_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;


--
-- Name: github_deliveries_seq_seq; Type: SEQUENCE OWNED BY; Schema: public; Owner: -
--

ALTER SEQUENCE public.github_deliveries_seq_seq OWNED BY public.github_deliveries.seq;


--
-- Name: github_installations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.github_installations (
    id bigint NOT NULL,
    registration_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    account_id bigint NOT NULL,
    account text NOT NULL,
    account_type text NOT NULL,
    polled_at timestamp with time zone,
    created_at timestamp with time zone
);


--
-- Name: github_review_apps; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.github_review_apps (
    workspace_id uuid NOT NULL,
    github_user_id bigint NOT NULL,
    slug text NOT NULL,
    created_by uuid NOT NULL,
    created_at timestamp with time zone
);


--
-- Name: invitations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.invitations (
    id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    email text NOT NULL,
    invited_by uuid NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    status text NOT NULL,
    created_at timestamp with time zone,
    updated_at timestamp with time zone
);


--
-- Name: labels; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.labels (
    id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    name text NOT NULL,
    color text NOT NULL,
    created_at timestamp with time zone,
    updated_at timestamp with time zone
);


--
-- Name: milestones; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.milestones (
    id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    project_id uuid NOT NULL,
    name text NOT NULL,
    description text NOT NULL,
    start_date date,
    due_date date,
    status text NOT NULL,
    created_at timestamp with time zone,
    updated_at timestamp with time zone
);


--
-- Name: notifications; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.notifications (
    id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    recipient_id uuid NOT NULL,
    kind text NOT NULL,
    task_id uuid NOT NULL,
    comment_id uuid,
    actor_kind text NOT NULL,
    actor_principal_kind text,
    actor_principal_id uuid,
    on_behalf_kind text,
    on_behalf_id uuid,
    rule_id uuid,
    created_at timestamp with time zone NOT NULL,
    read_at timestamp with time zone,
    snoozed_until timestamp with time zone
);


--
-- Name: oauth_clients; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.oauth_clients (
    id uuid NOT NULL,
    name text NOT NULL,
    redirect_uris jsonb NOT NULL,
    created_at timestamp with time zone,
    first_connected_at timestamp with time zone
);


--
-- Name: oauth_codes; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.oauth_codes (
    hash bytea NOT NULL,
    connection_id uuid NOT NULL,
    redirect_uri text NOT NULL,
    code_challenge text NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    used_at timestamp with time zone
);


--
-- Name: oauth_connections; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.oauth_connections (
    id uuid NOT NULL,
    user_id uuid NOT NULL,
    client_id uuid NOT NULL,
    connected_at timestamp with time zone NOT NULL,
    last_used_at timestamp with time zone
);


--
-- Name: oauth_requests; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.oauth_requests (
    id uuid NOT NULL,
    client_id uuid NOT NULL,
    redirect_uri text NOT NULL,
    code_challenge text NOT NULL,
    state text NOT NULL,
    expires_at timestamp with time zone NOT NULL
);


--
-- Name: oauth_tokens; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.oauth_tokens (
    hash bytea NOT NULL,
    connection_id uuid NOT NULL,
    kind text NOT NULL,
    expires_at timestamp with time zone NOT NULL,
    used_at timestamp with time zone,
    created_at timestamp with time zone
);


--
-- Name: outbox; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.outbox (
    id uuid NOT NULL,
    seq bigint NOT NULL,
    workspace_id uuid NOT NULL,
    payload jsonb NOT NULL,
    created_at timestamp with time zone NOT NULL,
    sent_at timestamp with time zone
);


--
-- Name: outbox_seq_seq; Type: SEQUENCE; Schema: public; Owner: -
--

CREATE SEQUENCE public.outbox_seq_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;


--
-- Name: outbox_seq_seq; Type: SEQUENCE OWNED BY; Schema: public; Owner: -
--

ALTER SEQUENCE public.outbox_seq_seq OWNED BY public.outbox.seq;


--
-- Name: project_autofix_settings; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.project_autofix_settings (
    project_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    enabled boolean NOT NULL,
    github_repository_id bigint,
    work_repository_id uuid,
    agent_id uuid,
    contact_user_id uuid,
    enabled_at timestamp with time zone
);


--
-- Name: project_participants; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.project_participants (
    project_id uuid NOT NULL,
    kind text NOT NULL,
    participant_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    created_at timestamp with time zone
);


--
-- Name: project_property_selections; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.project_property_selections (
    project_id uuid NOT NULL,
    property_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    created_at timestamp with time zone
);


--
-- Name: project_work_repositories; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.project_work_repositories (
    id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    project_id uuid NOT NULL,
    github_repository_id bigint NOT NULL,
    full_name text NOT NULL,
    installation_id bigint NOT NULL,
    description text NOT NULL,
    sandbox_image text NOT NULL,
    created_at timestamp with time zone
);


--
-- Name: projects; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.projects (
    id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    key text NOT NULL,
    name text NOT NULL,
    description text NOT NULL,
    start_date date,
    end_date date,
    status text NOT NULL,
    visibility text NOT NULL,
    owner_id uuid NOT NULL,
    next_task_number bigint DEFAULT 1 NOT NULL,
    archived_at timestamp with time zone,
    created_at timestamp with time zone,
    updated_at timestamp with time zone
);


--
-- Name: property_definitions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.property_definitions (
    id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    project_id uuid,
    name text NOT NULL,
    type text NOT NULL,
    options jsonb NOT NULL,
    "position" bigint NOT NULL,
    archived boolean NOT NULL,
    created_at timestamp with time zone,
    updated_at timestamp with time zone
);


--
-- Name: pull_request_reviews; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.pull_request_reviews (
    pull_request_id uuid NOT NULL,
    reviewer bigint NOT NULL,
    workspace_id uuid NOT NULL,
    review_id bigint NOT NULL,
    state text NOT NULL,
    submitted_at timestamp with time zone NOT NULL
);


--
-- Name: pull_requests; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.pull_requests (
    id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    repository_id bigint NOT NULL,
    repository_name text DEFAULT ''::text NOT NULL,
    number bigint NOT NULL,
    title text NOT NULL,
    head_ref text NOT NULL,
    head_sha text NOT NULL,
    url text NOT NULL,
    state text NOT NULL,
    draft boolean NOT NULL,
    author_id bigint DEFAULT 0 NOT NULL,
    author_login text DEFAULT ''::text NOT NULL,
    author_is_bot boolean DEFAULT false NOT NULL,
    review text NOT NULL,
    github_updated_at timestamp with time zone NOT NULL,
    opened_announced boolean DEFAULT false NOT NULL,
    comment_id bigint DEFAULT 0 NOT NULL
);


--
-- Name: rule_processed; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.rule_processed (
    occurrence_id uuid NOT NULL,
    processed_at timestamp with time zone NOT NULL
);


--
-- Name: rule_runs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.rule_runs (
    id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    rule_id uuid NOT NULL,
    occurrence_id uuid NOT NULL,
    task_id uuid NOT NULL,
    outcome text NOT NULL,
    detail text NOT NULL,
    at timestamp with time zone NOT NULL
);


--
-- Name: rule_seeds; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.rule_seeds (
    workspace_id uuid NOT NULL,
    seed_key text NOT NULL,
    created_at timestamp with time zone
);


--
-- Name: rules; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.rules (
    id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    project_id uuid,
    name text NOT NULL,
    enabled boolean NOT NULL,
    "position" bigint NOT NULL,
    trigger jsonb NOT NULL,
    conditions jsonb NOT NULL,
    actions jsonb NOT NULL,
    created_at timestamp with time zone,
    updated_at timestamp with time zone
);


--
-- Name: statuses; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.statuses (
    id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    name text NOT NULL,
    color text NOT NULL,
    category text NOT NULL,
    duplicate boolean NOT NULL,
    "position" bigint NOT NULL,
    created_at timestamp with time zone,
    updated_at timestamp with time zone
);


--
-- Name: task_activities; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.task_activities (
    id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    task_id uuid NOT NULL,
    kind text NOT NULL,
    actor_kind text NOT NULL,
    actor_principal_kind text,
    actor_principal_id uuid,
    on_behalf_kind text,
    on_behalf_id uuid,
    rule_id uuid,
    changes jsonb NOT NULL,
    related_task_id uuid,
    pull_request_repository text,
    pull_request_number bigint,
    pull_request_url text,
    at timestamp with time zone NOT NULL
);


--
-- Name: task_aliases; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.task_aliases (
    project_id uuid NOT NULL,
    number bigint NOT NULL,
    task_id uuid NOT NULL,
    workspace_id uuid NOT NULL
);


--
-- Name: task_assignees; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.task_assignees (
    task_id uuid NOT NULL,
    kind text NOT NULL,
    assignee_id uuid NOT NULL,
    workspace_id uuid NOT NULL
);


--
-- Name: task_labels; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.task_labels (
    task_id uuid NOT NULL,
    label_id uuid NOT NULL,
    workspace_id uuid NOT NULL
);


--
-- Name: task_pull_request_unlinks; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.task_pull_request_unlinks (
    task_id uuid NOT NULL,
    pull_request_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    created_at timestamp with time zone
);


--
-- Name: task_pull_requests; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.task_pull_requests (
    task_id uuid NOT NULL,
    pull_request_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    linked_by text NOT NULL,
    kind text DEFAULT 'closes'::text NOT NULL,
    created_at timestamp with time zone
);


--
-- Name: task_relations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.task_relations (
    id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    from_task_id uuid NOT NULL,
    to_task_id uuid NOT NULL,
    kind text NOT NULL,
    created_at timestamp with time zone
);


--
-- Name: task_subscriptions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.task_subscriptions (
    workspace_id uuid NOT NULL,
    task_id uuid NOT NULL,
    user_id uuid NOT NULL,
    created_at timestamp with time zone
);


--
-- Name: tasks; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.tasks (
    id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    project_id uuid NOT NULL,
    number bigint NOT NULL,
    title text NOT NULL,
    body text NOT NULL,
    status_id uuid NOT NULL,
    start_date date,
    due_date date,
    milestone_id uuid,
    parent_id uuid,
    properties jsonb DEFAULT '{}'::jsonb NOT NULL,
    created_by_kind text NOT NULL,
    created_by_id uuid NOT NULL,
    created_at timestamp with time zone,
    updated_at timestamp with time zone,
    handed_back boolean DEFAULT false NOT NULL,
    issue_repository_id bigint,
    issue_repository_name text,
    issue_number bigint,
    issue_url text
);


--
-- Name: team_members; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.team_members (
    team_id uuid NOT NULL,
    user_id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    role text NOT NULL,
    created_at timestamp with time zone
);


--
-- Name: teams; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.teams (
    id uuid NOT NULL,
    workspace_id uuid NOT NULL,
    name text NOT NULL,
    created_at timestamp with time zone,
    updated_at timestamp with time zone
);


--
-- Name: users; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.users (
    id uuid NOT NULL,
    auth_subject text NOT NULL,
    email text,
    email_verified boolean DEFAULT false NOT NULL,
    display_name text NOT NULL,
    system_admin boolean DEFAULT false NOT NULL,
    service_account boolean DEFAULT false NOT NULL,
    disabled_at timestamp with time zone,
    created_at timestamp with time zone,
    updated_at timestamp with time zone
);


--
-- Name: workspace_members; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.workspace_members (
    workspace_id uuid NOT NULL,
    principal_kind text NOT NULL,
    principal_id uuid NOT NULL,
    role text NOT NULL,
    created_at timestamp with time zone
);


--
-- Name: workspaces; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.workspaces (
    id uuid NOT NULL,
    name text NOT NULL,
    description text DEFAULT ''::text NOT NULL,
    created_at timestamp with time zone,
    updated_at timestamp with time zone
);


--
-- Name: github_deliveries seq; Type: DEFAULT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.github_deliveries ALTER COLUMN seq SET DEFAULT nextval('public.github_deliveries_seq_seq'::regclass);


--
-- Name: outbox seq; Type: DEFAULT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.outbox ALTER COLUMN seq SET DEFAULT nextval('public.outbox_seq_seq'::regclass);


--
-- Data for Name: agent_push_claims; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.agent_push_claims (task_id, run_id) FROM stdin;
\.


--
-- Data for Name: agent_review_flows; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.agent_review_flows (id, workspace_id, task_id, trigger_run_id, requester_id, manual, implementer_id, implementer_model, implementer_effort, reviewer_id, reviewer_model, reviewer_effort, phase, round, run_id, last_run_id, since, end_reason, prs, created_at) FROM stdin;
\.


--
-- Data for Name: agent_run_branches; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.agent_run_branches (run_id, repository_id, full_name, name, pull_request, expected_head, head_moves, pushed_by_run) FROM stdin;
\.


--
-- Data for Name: agent_run_inputs; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.agent_run_inputs (run_id, seq, author_id, source, body, consumed_step) FROM stdin;
\.


--
-- Data for Name: agent_run_pull_requests; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.agent_run_pull_requests (workspace_id, repository_id, number, run_id, task_id, agent_id, full_name, created_at) FROM stdin;
\.


--
-- Data for Name: agent_run_questions; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.agent_run_questions (comment_id, run_id, agent_id, workspace_id, options, subtasks, approved_by, approved_task_ids, created_at) FROM stdin;
\.


--
-- Data for Name: agent_run_reviews; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.agent_run_reviews (run_id, repository_id, number, full_name, sha, github_review_id, summary, findings, created_at) FROM stdin;
\.


--
-- Data for Name: agent_run_steps; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.agent_run_steps (run_id, seq, kind, content, input_tokens, cache_write_tokens, cache_read_tokens, output_tokens, context_input_tokens, context_cache_write_tokens, context_cache_read_tokens, context_output_tokens, compacted, created_at) FROM stdin;
\.


--
-- Data for Name: agent_run_tool_results; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.agent_run_tool_results (run_id, step_seq, tool_use_id, tool, is_error, content, summary, created_at) FROM stdin;
\.


--
-- Data for Name: agent_runs; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.agent_runs (id, workspace_id, project_id, task_id, agent_id, requester_id, model, effort, mode, state, end_reason, input_tokens, cache_write_tokens, cache_read_tokens, output_tokens, token_limit, installation_id, sandbox_losses, created_at, started_at, ended_at, ci_wait_step_seq, ci_wait_tool_use_id, ci_wait_repository_id, ci_wait_full_name, ci_wait_sha, ci_wait_pull_request, ci_wait_since, ci_failures, last_ci, reply_wait_step_seq, reply_wait_tool_use_id, reply_wait_comment_id, reply_wait_since, waited_ms, review_flow_id, automated) FROM stdin;
\.


--
-- Data for Name: agent_settings; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.agent_settings (workspace_id, run_token_limit, max_concurrent_runs, monthly_token_budget, reviewer_agent_id, max_review_lines) FROM stdin;
\.


--
-- Data for Name: agent_token_usage; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.agent_token_usage (workspace_id, month, weighted) FROM stdin;
\.


--
-- Data for Name: agents; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.agents (id, workspace_id, name, display_name, model, instructions, effort, created_at, updated_at) FROM stdin;
\.


--
-- Data for Name: attachments; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.attachments (id, workspace_id, task_id, uploader_kind, uploader_id, file_name, content_type, size, created_at) FROM stdin;
\.


--
-- Data for Name: automation_requests; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.automation_requests (id, workspace_id, kind, pull_request_id, head_sha, failed_at, state, reason, next_attempt_at, created_at, finished_at, main_pending_since) FROM stdin;
\.


--
-- Data for Name: comments; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.comments (id, workspace_id, task_id, parent_id, author_kind, author_id, rule_id, body, deleted, edited_at, created_at, updated_at) FROM stdin;
01a29edf-20a8-70bb-a530-c93f3c8bcc3b	01a29edf-1b27-76ca-a715-d2c61a64ee7d	01a29edf-1cbd-7b1f-b21b-cd7a14602d2e	\N	user	01a29edf-1ada-72ce-8002-d0840cbf747d	\N	既存のコメント	f	\N	2026-12-23 02:49:12.744059+09	2026-12-23 02:49:12.744059+09
\.


--
-- Data for Name: commit_checks; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.commit_checks (workspace_id, repository_id, sha, key, state, updated_at) FROM stdin;
\.


--
-- Data for Name: data_migrations; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.data_migrations (name, applied_at) FROM stdin;
2026-12-drop-legacy-github-tables	2026-12-23 02:49:09.493998+09
2026-12-status-categories	2026-12-23 02:49:09.603789+09
2026-12-agent-api-key	2026-12-23 02:49:09.604484+09
2026-12-agent-runs-active-waiting-ci	2026-12-23 02:49:09.605856+09
2026-12-project-context	2026-12-23 02:49:09.606465+09
2026-12-agent-runs-active-waiting-reply	2026-12-23 02:49:09.607547+09
\.


--
-- Data for Name: github_app_intents; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.github_app_intents (id, user_id, workspace_id, registration_id, purpose, state, expires_at) FROM stdin;
\.


--
-- Data for Name: github_apps; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.github_apps (registration_id, workspace_id, purpose, app_id, slug, name, html_url, client_id, owner_id, owner_login, owner_type, created_by, created_at, secrets) FROM stdin;
\.


--
-- Data for Name: github_comment_requests; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.github_comment_requests (pull_request_id, workspace_id, attempts, next_attempt_at) FROM stdin;
\.


--
-- Data for Name: github_deliveries; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.github_deliveries (id, registration_id, workspace_id, seq, event, payload, attempts, next_attempt_at, received_at, processed_at, failed_at) FROM stdin;
\.


--
-- Data for Name: github_installations; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.github_installations (id, registration_id, workspace_id, account_id, account, account_type, polled_at, created_at) FROM stdin;
\.


--
-- Data for Name: github_review_apps; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.github_review_apps (workspace_id, github_user_id, slug, created_by, created_at) FROM stdin;
\.


--
-- Data for Name: invitations; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.invitations (id, workspace_id, email, invited_by, expires_at, status, created_at, updated_at) FROM stdin;
01a29edf-1d63-7762-9254-65e578de2b3a	01a29edf-1b27-76ca-a715-d2c61a64ee7d	bob@example.com	01a29edf-1ada-72ce-8002-d0840cbf747d	2026-12-24 02:49:11.907478+09	accepted	2026-12-23 02:49:11.907493+09	2026-12-23 02:49:12.27087+09
\.


--
-- Data for Name: labels; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.labels (id, workspace_id, name, color, created_at, updated_at) FROM stdin;
01a29edf-1bcf-79c7-92c1-d706a1558197	01a29edf-1b27-76ca-a715-d2c61a64ee7d	既存のラベル	#64748b	2026-12-23 02:49:11.503653+09	2026-12-23 02:49:11.503653+09
\.


--
-- Data for Name: milestones; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.milestones (id, workspace_id, project_id, name, description, start_date, due_date, status, created_at, updated_at) FROM stdin;
\.


--
-- Data for Name: notifications; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.notifications (id, workspace_id, recipient_id, kind, task_id, comment_id, actor_kind, actor_principal_kind, actor_principal_id, on_behalf_kind, on_behalf_id, rule_id, created_at, read_at, snoozed_until) FROM stdin;
01a29edf-1fd0-7708-a171-49aac555e577	01a29edf-1b27-76ca-a715-d2c61a64ee7d	01a29edf-1e99-77c0-bf24-278ec39bce7c	assigned	01a29edf-1cbd-7b1f-b21b-cd7a14602d2e	\N	user	user	01a29edf-1ada-72ce-8002-d0840cbf747d	\N	\N	\N	2026-12-23 02:49:12.52846+09	\N	\N
01a29edf-20ab-7cd9-89c3-f9200fce202a	01a29edf-1b27-76ca-a715-d2c61a64ee7d	01a29edf-1e99-77c0-bf24-278ec39bce7c	commented	01a29edf-1cbd-7b1f-b21b-cd7a14602d2e	01a29edf-20a8-70bb-a530-c93f3c8bcc3b	user	user	01a29edf-1ada-72ce-8002-d0840cbf747d	\N	\N	\N	2026-12-23 02:49:12.747839+09	\N	\N
\.


--
-- Data for Name: oauth_clients; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.oauth_clients (id, name, redirect_uris, created_at, first_connected_at) FROM stdin;
\.


--
-- Data for Name: oauth_codes; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.oauth_codes (hash, connection_id, redirect_uri, code_challenge, expires_at, used_at) FROM stdin;
\.


--
-- Data for Name: oauth_connections; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.oauth_connections (id, user_id, client_id, connected_at, last_used_at) FROM stdin;
\.


--
-- Data for Name: oauth_requests; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.oauth_requests (id, client_id, redirect_uri, code_challenge, state, expires_at) FROM stdin;
\.


--
-- Data for Name: oauth_tokens; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.oauth_tokens (hash, connection_id, kind, expires_at, used_at, created_at) FROM stdin;
\.


--
-- Data for Name: outbox; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.outbox (id, seq, workspace_id, payload, created_at, sent_at) FROM stdin;
01a29edf-1cc1-749f-841f-bf82ebb96f73	1	01a29edf-1b27-76ca-a715-d2c61a64ee7d	{"at": "2026-12-23T02:49:11.7453+09:00", "id": "01a29edf-1cc1-749f-841f-bf82ebb96f73", "kind": "task_created", "actor": {"kind": "user", "principal": {"id": "01a29edf-1ada-72ce-8002-d0840cbf747d", "kind": "user"}}, "depth": 0, "taskId": "01a29edf-1cbd-7b1f-b21b-cd7a14602d2e", "changes": [], "snapshot": {"labels": [], "status": "01a29edf-1b28-79b8-b75f-ac88523bc458", "hasParent": false, "properties": {}, "pullRequests": {"open": 0, "draft": 0, "closed": 0, "merged": 0}}, "projectId": "01a29edf-1c32-701b-9dbb-89ea758637ff", "workspaceId": "01a29edf-1b27-76ca-a715-d2c61a64ee7d"}	2026-12-23 02:49:11.7453+09	\N
01a29edf-1fd1-7ce0-8671-60e470e9ab22	2	01a29edf-1b27-76ca-a715-d2c61a64ee7d	{"at": "2026-12-23T02:49:12.529842+09:00", "id": "01a29edf-1fd1-7ce0-8671-60e470e9ab22", "kind": "task_updated", "actor": {"kind": "user", "principal": {"id": "01a29edf-1ada-72ce-8002-d0840cbf747d", "kind": "user"}}, "depth": 0, "taskId": "01a29edf-1cbd-7b1f-b21b-cd7a14602d2e", "changes": [{"to": [{"id": "01a29edf-1e99-77c0-bf24-278ec39bce7c", "kind": "user"}], "from": [], "field": "assignees"}], "snapshot": {"labels": [], "status": "01a29edf-1b28-79b8-b75f-ac88523bc458", "hasParent": false, "properties": {}, "pullRequests": {"open": 0, "draft": 0, "closed": 0, "merged": 0}}, "projectId": "01a29edf-1c32-701b-9dbb-89ea758637ff", "workspaceId": "01a29edf-1b27-76ca-a715-d2c61a64ee7d"}	2026-12-23 02:49:12.529842+09	\N
01a29edf-2034-7416-a752-01d0afbccc66	3	01a29edf-1b27-76ca-a715-d2c61a64ee7d	{"at": "2026-12-23T02:49:12.628267+09:00", "id": "01a29edf-2034-7416-a752-01d0afbccc66", "kind": "task_updated", "actor": {"kind": "user", "principal": {"id": "01a29edf-1ada-72ce-8002-d0840cbf747d", "kind": "user"}}, "depth": 0, "taskId": "01a29edf-1cbd-7b1f-b21b-cd7a14602d2e", "changes": [{"to": ["01a29edf-1bcf-79c7-92c1-d706a1558197"], "from": [], "field": "labels"}], "snapshot": {"labels": ["01a29edf-1bcf-79c7-92c1-d706a1558197"], "status": "01a29edf-1b28-79b8-b75f-ac88523bc458", "hasParent": false, "properties": {}, "pullRequests": {"open": 0, "draft": 0, "closed": 0, "merged": 0}}, "projectId": "01a29edf-1c32-701b-9dbb-89ea758637ff", "workspaceId": "01a29edf-1b27-76ca-a715-d2c61a64ee7d"}	2026-12-23 02:49:12.628267+09	\N
01a29edf-20ad-700f-8b54-778c611ab01f	4	01a29edf-1b27-76ca-a715-d2c61a64ee7d	{"at": "2026-12-23T02:49:12.749002+09:00", "id": "01a29edf-20ad-700f-8b54-778c611ab01f", "kind": "comment_added", "actor": {"kind": "user", "principal": {"id": "01a29edf-1ada-72ce-8002-d0840cbf747d", "kind": "user"}}, "depth": 0, "taskId": "01a29edf-1cbd-7b1f-b21b-cd7a14602d2e", "changes": [], "snapshot": {"labels": ["01a29edf-1bcf-79c7-92c1-d706a1558197"], "status": "01a29edf-1b28-79b8-b75f-ac88523bc458", "hasParent": false, "properties": {}, "pullRequests": {"open": 0, "draft": 0, "closed": 0, "merged": 0}}, "projectId": "01a29edf-1c32-701b-9dbb-89ea758637ff", "workspaceId": "01a29edf-1b27-76ca-a715-d2c61a64ee7d"}	2026-12-23 02:49:12.749002+09	\N
\.


--
-- Data for Name: project_autofix_settings; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.project_autofix_settings (project_id, workspace_id, enabled, github_repository_id, work_repository_id, agent_id, contact_user_id, enabled_at) FROM stdin;
\.


--
-- Data for Name: project_participants; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.project_participants (project_id, kind, participant_id, workspace_id, created_at) FROM stdin;
01a29edf-1c32-701b-9dbb-89ea758637ff	user	01a29edf-1ada-72ce-8002-d0840cbf747d	01a29edf-1b27-76ca-a715-d2c61a64ee7d	2026-12-23 02:49:11.602835+09
\.


--
-- Data for Name: project_property_selections; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.project_property_selections (project_id, property_id, workspace_id, created_at) FROM stdin;
\.


--
-- Data for Name: project_work_repositories; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.project_work_repositories (id, workspace_id, project_id, github_repository_id, full_name, installation_id, description, sandbox_image, created_at) FROM stdin;
\.


--
-- Data for Name: projects; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.projects (id, workspace_id, key, name, description, start_date, end_date, status, visibility, owner_id, next_task_number, archived_at, created_at, updated_at) FROM stdin;
01a29edf-1c32-701b-9dbb-89ea758637ff	01a29edf-1b27-76ca-a715-d2c61a64ee7d	SEED	既存のプロジェクト		\N	\N	not_started	public	01a29edf-1ada-72ce-8002-d0840cbf747d	2	\N	2026-12-23 02:49:11.602033+09	2026-12-23 02:49:11.602033+09
\.


--
-- Data for Name: property_definitions; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.property_definitions (id, workspace_id, project_id, name, type, options, "position", archived, created_at, updated_at) FROM stdin;
\.


--
-- Data for Name: pull_request_reviews; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.pull_request_reviews (pull_request_id, reviewer, workspace_id, review_id, state, submitted_at) FROM stdin;
\.


--
-- Data for Name: pull_requests; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.pull_requests (id, workspace_id, repository_id, repository_name, number, title, head_ref, head_sha, url, state, draft, author_id, author_login, author_is_bot, review, github_updated_at, opened_announced, comment_id) FROM stdin;
\.


--
-- Data for Name: rule_processed; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.rule_processed (occurrence_id, processed_at) FROM stdin;
\.


--
-- Data for Name: rule_runs; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.rule_runs (id, workspace_id, rule_id, occurrence_id, task_id, outcome, detail, at) FROM stdin;
\.


--
-- Data for Name: rule_seeds; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.rule_seeds (workspace_id, seed_key, created_at) FROM stdin;
01a29edf-1b27-76ca-a715-d2c61a64ee7d	cancel_children	2026-12-23 02:49:11.337665+09
01a29edf-1b27-76ca-a715-d2c61a64ee7d	pull_request_opened	2026-12-23 02:49:11.339725+09
01a29edf-1b27-76ca-a715-d2c61a64ee7d	pull_request_merged	2026-12-23 02:49:11.340411+09
\.


--
-- Data for Name: rules; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.rules (id, workspace_id, project_id, name, enabled, "position", trigger, conditions, actions, created_at, updated_at) FROM stdin;
01a29edf-1b29-79c4-b515-504a76ff676e	01a29edf-1b27-76ca-a715-d2c61a64ee7d	\N	親タスクがキャンセルされたら子タスクもキャンセルにする	t	0	{"to": {"category": "canceled"}, "kind": "status_changed"}	[]	[{"kind": "set_status", "label": "00000000-0000-0000-0000-000000000000", "status": {"category": "canceled"}, "target": "children", "property": "00000000-0000-0000-0000-000000000000"}]	2026-12-23 02:49:11.339177+09	2026-12-23 02:49:11.339177+09
01a29edf-1b29-79cf-bd09-9c9d6fac9530	01a29edf-1b27-76ca-a715-d2c61a64ee7d	\N	PR が作られたらレビュー待ちにする	t	1	{"kind": "pull_request_opened"}	[]	[{"kind": "set_status", "label": "00000000-0000-0000-0000-000000000000", "status": {"category": "in_review"}, "target": "self", "property": "00000000-0000-0000-0000-000000000000"}]	2026-12-23 02:49:11.340218+09	2026-12-23 02:49:11.340218+09
01a29edf-1b29-79d3-b0b4-08f97bf35a56	01a29edf-1b27-76ca-a715-d2c61a64ee7d	\N	PR がすべてマージされたら完了にする	t	2	{"kind": "pull_request_merged"}	[{"kind": "all_pull_requests_merged", "label": "00000000-0000-0000-0000-000000000000", "subtask": false, "property": "00000000-0000-0000-0000-000000000000"}]	[{"kind": "set_status", "label": "00000000-0000-0000-0000-000000000000", "status": {"category": "done"}, "target": "self", "property": "00000000-0000-0000-0000-000000000000"}]	2026-12-23 02:49:11.340792+09	2026-12-23 02:49:11.340792+09
\.


--
-- Data for Name: statuses; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.statuses (id, workspace_id, name, color, category, duplicate, "position", created_at, updated_at) FROM stdin;
01a29edf-1b28-79b4-8c84-4a0e0b9a6cc8	01a29edf-1b27-76ca-a715-d2c61a64ee7d	Backlog	#94a3b8	backlog	f	0	2026-12-23 02:49:11.336667+09	2026-12-23 02:49:11.336667+09
01a29edf-1b28-79b8-b75f-ac88523bc458	01a29edf-1b27-76ca-a715-d2c61a64ee7d	ToDo	#64748b	not_started	f	1	2026-12-23 02:49:11.336667+09	2026-12-23 02:49:11.336667+09
01a29edf-1b28-79bc-b192-6d2a5b93dc9d	01a29edf-1b27-76ca-a715-d2c61a64ee7d	In Progress	#ca8a04	in_progress	f	2	2026-12-23 02:49:11.336667+09	2026-12-23 02:49:11.336667+09
01a29edf-1b28-79c0-96b2-80d2dcf015cc	01a29edf-1b27-76ca-a715-d2c61a64ee7d	On Hold	#9333ea	on_hold	f	3	2026-12-23 02:49:11.336667+09	2026-12-23 02:49:11.336667+09
01a29edf-1b28-79e7-9224-b3813aee2f87	01a29edf-1b27-76ca-a715-d2c61a64ee7d	In Review	#16a34a	in_review	f	4	2026-12-23 02:49:11.336667+09	2026-12-23 02:49:11.336667+09
01a29edf-1b28-79ee-bc61-e1c2fa1a5edb	01a29edf-1b27-76ca-a715-d2c61a64ee7d	Done	#2563eb	done	f	5	2026-12-23 02:49:11.336667+09	2026-12-23 02:49:11.336667+09
01a29edf-1b28-79f2-88df-bcb5e528d71d	01a29edf-1b27-76ca-a715-d2c61a64ee7d	Cancel	#9ca3af	canceled	f	6	2026-12-23 02:49:11.336667+09	2026-12-23 02:49:11.336667+09
01a29edf-1b28-79f3-bbc4-434d865d84aa	01a29edf-1b27-76ca-a715-d2c61a64ee7d	Duplicate	#9ca3af	canceled	t	7	2026-12-23 02:49:11.336667+09	2026-12-23 02:49:11.336667+09
\.


--
-- Data for Name: task_activities; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.task_activities (id, workspace_id, task_id, kind, actor_kind, actor_principal_kind, actor_principal_id, on_behalf_kind, on_behalf_id, rule_id, changes, related_task_id, pull_request_repository, pull_request_number, pull_request_url, at) FROM stdin;
01a29edf-1cbe-7635-8c3e-4ff9214996f0	01a29edf-1b27-76ca-a715-d2c61a64ee7d	01a29edf-1cbd-7b1f-b21b-cd7a14602d2e	created	user	user	01a29edf-1ada-72ce-8002-d0840cbf747d	\N	\N	\N	[]	\N	\N	\N	\N	2026-12-23 02:49:11.742407+09
01a29edf-1fce-7b08-83ac-3c08571b5c4f	01a29edf-1b27-76ca-a715-d2c61a64ee7d	01a29edf-1cbd-7b1f-b21b-cd7a14602d2e	updated	user	user	01a29edf-1ada-72ce-8002-d0840cbf747d	\N	\N	\N	[{"to": [{"id": "01a29edf-1e99-77c0-bf24-278ec39bce7c", "kind": "user"}], "from": [], "field": "assignees"}]	\N	\N	\N	\N	2026-12-23 02:49:12.526723+09
01a29edf-2033-7553-91c5-1c06f8c0c495	01a29edf-1b27-76ca-a715-d2c61a64ee7d	01a29edf-1cbd-7b1f-b21b-cd7a14602d2e	updated	user	user	01a29edf-1ada-72ce-8002-d0840cbf747d	\N	\N	\N	[{"to": ["01a29edf-1bcf-79c7-92c1-d706a1558197"], "from": [], "field": "labels"}]	\N	\N	\N	\N	2026-12-23 02:49:12.627349+09
\.


--
-- Data for Name: task_aliases; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.task_aliases (project_id, number, task_id, workspace_id) FROM stdin;
\.


--
-- Data for Name: task_assignees; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.task_assignees (task_id, kind, assignee_id, workspace_id) FROM stdin;
01a29edf-1cbd-7b1f-b21b-cd7a14602d2e	user	01a29edf-1e99-77c0-bf24-278ec39bce7c	01a29edf-1b27-76ca-a715-d2c61a64ee7d
\.


--
-- Data for Name: task_labels; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.task_labels (task_id, label_id, workspace_id) FROM stdin;
01a29edf-1cbd-7b1f-b21b-cd7a14602d2e	01a29edf-1bcf-79c7-92c1-d706a1558197	01a29edf-1b27-76ca-a715-d2c61a64ee7d
\.


--
-- Data for Name: task_pull_request_unlinks; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.task_pull_request_unlinks (task_id, pull_request_id, workspace_id, created_at) FROM stdin;
\.


--
-- Data for Name: task_pull_requests; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.task_pull_requests (task_id, pull_request_id, workspace_id, linked_by, kind, created_at) FROM stdin;
\.


--
-- Data for Name: task_relations; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.task_relations (id, workspace_id, from_task_id, to_task_id, kind, created_at) FROM stdin;
\.


--
-- Data for Name: task_subscriptions; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.task_subscriptions (workspace_id, task_id, user_id, created_at) FROM stdin;
01a29edf-1b27-76ca-a715-d2c61a64ee7d	01a29edf-1cbd-7b1f-b21b-cd7a14602d2e	01a29edf-1ada-72ce-8002-d0840cbf747d	2026-12-23 02:49:11.743882+09
01a29edf-1b27-76ca-a715-d2c61a64ee7d	01a29edf-1cbd-7b1f-b21b-cd7a14602d2e	01a29edf-1e99-77c0-bf24-278ec39bce7c	2026-12-23 02:49:12.528052+09
\.


--
-- Data for Name: tasks; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.tasks (id, workspace_id, project_id, number, title, body, status_id, start_date, due_date, milestone_id, parent_id, properties, created_by_kind, created_by_id, created_at, updated_at, handed_back, issue_repository_id, issue_repository_name, issue_number, issue_url) FROM stdin;
01a29edf-1cbd-7b1f-b21b-cd7a14602d2e	01a29edf-1b27-76ca-a715-d2c61a64ee7d	01a29edf-1c32-701b-9dbb-89ea758637ff	1	既存のタスク		01a29edf-1b28-79b8-b75f-ac88523bc458	\N	\N	\N	\N	{}	user	01a29edf-1ada-72ce-8002-d0840cbf747d	2026-12-23 02:49:11.741747+09	2026-12-23 02:49:12.626067+09	f	\N	\N	\N	\N
\.


--
-- Data for Name: team_members; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.team_members (team_id, user_id, workspace_id, role, created_at) FROM stdin;
\.


--
-- Data for Name: teams; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.teams (id, workspace_id, name, created_at, updated_at) FROM stdin;
\.


--
-- Data for Name: users; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.users (id, auth_subject, email, email_verified, display_name, system_admin, service_account, disabled_at, created_at, updated_at) FROM stdin;
01a29edf-1e99-77c0-bf24-278ec39bce7c	bob	bob@example.com	t	Bob	f	f	\N	2026-12-23 02:49:12.217521+09	2026-12-23 02:49:12.217521+09
01a29edf-1ada-72ce-8002-d0840cbf747d	alice	alice@example.com	t	Alice	t	f	\N	2026-12-23 02:49:11.258581+09	2026-12-23 02:49:12.780911+09
\.


--
-- Data for Name: workspace_members; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.workspace_members (workspace_id, principal_kind, principal_id, role, created_at) FROM stdin;
01a29edf-1b27-76ca-a715-d2c61a64ee7d	user	01a29edf-1ada-72ce-8002-d0840cbf747d	admin	2026-12-23 02:49:11.336084+09
01a29edf-1b27-76ca-a715-d2c61a64ee7d	user	01a29edf-1e99-77c0-bf24-278ec39bce7c	member	2026-12-23 02:49:12.270436+09
\.


--
-- Data for Name: workspaces; Type: TABLE DATA; Schema: public; Owner: -
--

COPY public.workspaces (id, name, description, created_at, updated_at) FROM stdin;
01a29edf-1b27-76ca-a715-d2c61a64ee7d	既存のワークスペース		2026-12-23 02:49:11.335455+09	2026-12-23 02:49:12.269515+09
\.


--
-- Name: github_deliveries_seq_seq; Type: SEQUENCE SET; Schema: public; Owner: -
--

SELECT pg_catalog.setval('public.github_deliveries_seq_seq', 1, false);


--
-- Name: outbox_seq_seq; Type: SEQUENCE SET; Schema: public; Owner: -
--

SELECT pg_catalog.setval('public.outbox_seq_seq', 4, true);


--
-- Name: agent_push_claims agent_push_claims_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.agent_push_claims
    ADD CONSTRAINT agent_push_claims_pkey PRIMARY KEY (task_id);


--
-- Name: agent_review_flows agent_review_flows_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.agent_review_flows
    ADD CONSTRAINT agent_review_flows_pkey PRIMARY KEY (id);


--
-- Name: agent_run_branches agent_run_branches_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.agent_run_branches
    ADD CONSTRAINT agent_run_branches_pkey PRIMARY KEY (run_id, repository_id);


--
-- Name: agent_run_inputs agent_run_inputs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.agent_run_inputs
    ADD CONSTRAINT agent_run_inputs_pkey PRIMARY KEY (run_id, seq);


--
-- Name: agent_run_pull_requests agent_run_pull_requests_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.agent_run_pull_requests
    ADD CONSTRAINT agent_run_pull_requests_pkey PRIMARY KEY (workspace_id, repository_id, number);


--
-- Name: agent_run_questions agent_run_questions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.agent_run_questions
    ADD CONSTRAINT agent_run_questions_pkey PRIMARY KEY (comment_id);


--
-- Name: agent_run_reviews agent_run_reviews_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.agent_run_reviews
    ADD CONSTRAINT agent_run_reviews_pkey PRIMARY KEY (run_id, repository_id, number);


--
-- Name: agent_run_steps agent_run_steps_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.agent_run_steps
    ADD CONSTRAINT agent_run_steps_pkey PRIMARY KEY (run_id, seq);


--
-- Name: agent_run_tool_results agent_run_tool_results_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.agent_run_tool_results
    ADD CONSTRAINT agent_run_tool_results_pkey PRIMARY KEY (run_id, step_seq, tool_use_id);


--
-- Name: agent_runs agent_runs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.agent_runs
    ADD CONSTRAINT agent_runs_pkey PRIMARY KEY (id);


--
-- Name: agent_settings agent_settings_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.agent_settings
    ADD CONSTRAINT agent_settings_pkey PRIMARY KEY (workspace_id);


--
-- Name: agent_token_usage agent_token_usage_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.agent_token_usage
    ADD CONSTRAINT agent_token_usage_pkey PRIMARY KEY (workspace_id, month);


--
-- Name: agents agents_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.agents
    ADD CONSTRAINT agents_pkey PRIMARY KEY (id);


--
-- Name: attachments attachments_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.attachments
    ADD CONSTRAINT attachments_pkey PRIMARY KEY (id);


--
-- Name: automation_requests automation_requests_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.automation_requests
    ADD CONSTRAINT automation_requests_pkey PRIMARY KEY (id);


--
-- Name: comments comments_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.comments
    ADD CONSTRAINT comments_pkey PRIMARY KEY (id);


--
-- Name: commit_checks commit_checks_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.commit_checks
    ADD CONSTRAINT commit_checks_pkey PRIMARY KEY (workspace_id, repository_id, sha, key);


--
-- Name: data_migrations data_migrations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.data_migrations
    ADD CONSTRAINT data_migrations_pkey PRIMARY KEY (name);


--
-- Name: github_app_intents github_app_intents_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.github_app_intents
    ADD CONSTRAINT github_app_intents_pkey PRIMARY KEY (id);


--
-- Name: github_apps github_apps_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.github_apps
    ADD CONSTRAINT github_apps_pkey PRIMARY KEY (registration_id);


--
-- Name: github_comment_requests github_comment_requests_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.github_comment_requests
    ADD CONSTRAINT github_comment_requests_pkey PRIMARY KEY (pull_request_id);


--
-- Name: github_deliveries github_deliveries_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.github_deliveries
    ADD CONSTRAINT github_deliveries_pkey PRIMARY KEY (id);


--
-- Name: github_installations github_installations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.github_installations
    ADD CONSTRAINT github_installations_pkey PRIMARY KEY (id);


--
-- Name: github_review_apps github_review_apps_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.github_review_apps
    ADD CONSTRAINT github_review_apps_pkey PRIMARY KEY (workspace_id, github_user_id);


--
-- Name: invitations invitations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.invitations
    ADD CONSTRAINT invitations_pkey PRIMARY KEY (id);


--
-- Name: labels labels_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.labels
    ADD CONSTRAINT labels_pkey PRIMARY KEY (id);


--
-- Name: milestones milestones_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.milestones
    ADD CONSTRAINT milestones_pkey PRIMARY KEY (id);


--
-- Name: notifications notifications_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.notifications
    ADD CONSTRAINT notifications_pkey PRIMARY KEY (id);


--
-- Name: oauth_clients oauth_clients_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.oauth_clients
    ADD CONSTRAINT oauth_clients_pkey PRIMARY KEY (id);


--
-- Name: oauth_codes oauth_codes_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.oauth_codes
    ADD CONSTRAINT oauth_codes_pkey PRIMARY KEY (hash);


--
-- Name: oauth_connections oauth_connections_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.oauth_connections
    ADD CONSTRAINT oauth_connections_pkey PRIMARY KEY (id);


--
-- Name: oauth_requests oauth_requests_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.oauth_requests
    ADD CONSTRAINT oauth_requests_pkey PRIMARY KEY (id);


--
-- Name: oauth_tokens oauth_tokens_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.oauth_tokens
    ADD CONSTRAINT oauth_tokens_pkey PRIMARY KEY (hash);


--
-- Name: outbox outbox_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.outbox
    ADD CONSTRAINT outbox_pkey PRIMARY KEY (id);


--
-- Name: project_autofix_settings project_autofix_settings_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.project_autofix_settings
    ADD CONSTRAINT project_autofix_settings_pkey PRIMARY KEY (project_id);


--
-- Name: project_participants project_participants_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.project_participants
    ADD CONSTRAINT project_participants_pkey PRIMARY KEY (project_id, kind, participant_id);


--
-- Name: project_property_selections project_property_selections_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.project_property_selections
    ADD CONSTRAINT project_property_selections_pkey PRIMARY KEY (project_id, property_id);


--
-- Name: project_work_repositories project_work_repositories_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.project_work_repositories
    ADD CONSTRAINT project_work_repositories_pkey PRIMARY KEY (id);


--
-- Name: projects projects_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.projects
    ADD CONSTRAINT projects_pkey PRIMARY KEY (id);


--
-- Name: property_definitions property_definitions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.property_definitions
    ADD CONSTRAINT property_definitions_pkey PRIMARY KEY (id);


--
-- Name: pull_request_reviews pull_request_reviews_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.pull_request_reviews
    ADD CONSTRAINT pull_request_reviews_pkey PRIMARY KEY (pull_request_id, reviewer);


--
-- Name: pull_requests pull_requests_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.pull_requests
    ADD CONSTRAINT pull_requests_pkey PRIMARY KEY (id);


--
-- Name: rule_processed rule_processed_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.rule_processed
    ADD CONSTRAINT rule_processed_pkey PRIMARY KEY (occurrence_id);


--
-- Name: rule_runs rule_runs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.rule_runs
    ADD CONSTRAINT rule_runs_pkey PRIMARY KEY (id);


--
-- Name: rule_seeds rule_seeds_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.rule_seeds
    ADD CONSTRAINT rule_seeds_pkey PRIMARY KEY (workspace_id, seed_key);


--
-- Name: rules rules_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.rules
    ADD CONSTRAINT rules_pkey PRIMARY KEY (id);


--
-- Name: statuses statuses_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.statuses
    ADD CONSTRAINT statuses_pkey PRIMARY KEY (id);


--
-- Name: task_activities task_activities_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_activities
    ADD CONSTRAINT task_activities_pkey PRIMARY KEY (id);


--
-- Name: task_aliases task_aliases_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_aliases
    ADD CONSTRAINT task_aliases_pkey PRIMARY KEY (project_id, number);


--
-- Name: task_assignees task_assignees_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_assignees
    ADD CONSTRAINT task_assignees_pkey PRIMARY KEY (task_id, kind, assignee_id);


--
-- Name: task_labels task_labels_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_labels
    ADD CONSTRAINT task_labels_pkey PRIMARY KEY (task_id, label_id);


--
-- Name: task_pull_request_unlinks task_pull_request_unlinks_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_pull_request_unlinks
    ADD CONSTRAINT task_pull_request_unlinks_pkey PRIMARY KEY (task_id, pull_request_id);


--
-- Name: task_pull_requests task_pull_requests_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_pull_requests
    ADD CONSTRAINT task_pull_requests_pkey PRIMARY KEY (task_id, pull_request_id);


--
-- Name: task_relations task_relations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_relations
    ADD CONSTRAINT task_relations_pkey PRIMARY KEY (id);


--
-- Name: task_subscriptions task_subscriptions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.task_subscriptions
    ADD CONSTRAINT task_subscriptions_pkey PRIMARY KEY (task_id, user_id);


--
-- Name: tasks tasks_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.tasks
    ADD CONSTRAINT tasks_pkey PRIMARY KEY (id);


--
-- Name: team_members team_members_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.team_members
    ADD CONSTRAINT team_members_pkey PRIMARY KEY (team_id, user_id);


--
-- Name: teams teams_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.teams
    ADD CONSTRAINT teams_pkey PRIMARY KEY (id);


--
-- Name: users users_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.users
    ADD CONSTRAINT users_pkey PRIMARY KEY (id);


--
-- Name: workspace_members workspace_members_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workspace_members
    ADD CONSTRAINT workspace_members_pkey PRIMARY KEY (workspace_id, principal_kind, principal_id);


--
-- Name: workspaces workspaces_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.workspaces
    ADD CONSTRAINT workspaces_pkey PRIMARY KEY (id);


--
-- Name: idx_agent_review_flows_phase; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_agent_review_flows_phase ON public.agent_review_flows USING btree (phase);


--
-- Name: idx_agent_review_flows_task; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_agent_review_flows_task ON public.agent_review_flows USING btree (task_id);


--
-- Name: idx_agent_review_flows_trigger; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_agent_review_flows_trigger ON public.agent_review_flows USING btree (trigger_run_id);


--
-- Name: idx_agent_run_pull_requests_run; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_agent_run_pull_requests_run ON public.agent_run_pull_requests USING btree (run_id);


--
-- Name: idx_agent_run_pull_requests_task; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_agent_run_pull_requests_task ON public.agent_run_pull_requests USING btree (task_id);


--
-- Name: idx_agent_run_questions_run; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_agent_run_questions_run ON public.agent_run_questions USING btree (run_id);


--
-- Name: idx_agent_runs_active; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_agent_runs_active ON public.agent_runs USING btree (task_id, agent_id) WHERE ((state = 'queued'::text) OR (state = 'running'::text) OR (state = 'waiting_ci'::text) OR (state = 'waiting_reply'::text));


--
-- Name: idx_agent_runs_state; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_agent_runs_state ON public.agent_runs USING btree (state);


--
-- Name: idx_agent_runs_workspace_task; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_agent_runs_workspace_task ON public.agent_runs USING btree (workspace_id, task_id);


--
-- Name: idx_agents_workspace_name; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_agents_workspace_name ON public.agents USING btree (workspace_id, name);


--
-- Name: idx_attachments_task; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_attachments_task ON public.attachments USING btree (task_id);


--
-- Name: idx_automation_requests_ready; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_automation_requests_ready ON public.automation_requests USING btree (next_attempt_at) WHERE (state = 'pending'::text);


--
-- Name: idx_automation_requests_target; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_automation_requests_target ON public.automation_requests USING btree (pull_request_id, head_sha, kind);


--
-- Name: idx_automation_requests_workspace; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_automation_requests_workspace ON public.automation_requests USING btree (workspace_id);


--
-- Name: idx_comments_task; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_comments_task ON public.comments USING btree (task_id);


--
-- Name: idx_commit_checks_updated; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_commit_checks_updated ON public.commit_checks USING btree (updated_at);


--
-- Name: idx_github_app_intents_user; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_github_app_intents_user ON public.github_app_intents USING btree (user_id);


--
-- Name: idx_github_app_intents_workspace; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_github_app_intents_workspace ON public.github_app_intents USING btree (workspace_id);


--
-- Name: idx_github_apps_app_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_github_apps_app_id ON public.github_apps USING btree (app_id);


--
-- Name: idx_github_apps_workspace_purpose; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_github_apps_workspace_purpose ON public.github_apps USING btree (workspace_id, purpose);


--
-- Name: idx_github_comment_requests_next; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_github_comment_requests_next ON public.github_comment_requests USING btree (next_attempt_at);


--
-- Name: idx_github_comment_requests_workspace; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_github_comment_requests_workspace ON public.github_comment_requests USING btree (workspace_id);


--
-- Name: idx_github_deliveries_ready; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_github_deliveries_ready ON public.github_deliveries USING btree (seq) WHERE ((processed_at IS NULL) AND (failed_at IS NULL));


--
-- Name: idx_github_deliveries_seq; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_github_deliveries_seq ON public.github_deliveries USING btree (seq);


--
-- Name: idx_github_installations_registration; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_github_installations_registration ON public.github_installations USING btree (registration_id);


--
-- Name: idx_github_installations_workspace; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_github_installations_workspace ON public.github_installations USING btree (workspace_id);


--
-- Name: idx_invitations_email; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_invitations_email ON public.invitations USING btree (email);


--
-- Name: idx_invitations_pending; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_invitations_pending ON public.invitations USING btree (workspace_id, email) WHERE (status = 'pending'::text);


--
-- Name: idx_labels_workspace_name; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_labels_workspace_name ON public.labels USING btree (workspace_id, name);


--
-- Name: idx_milestones_project; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_milestones_project ON public.milestones USING btree (project_id);


--
-- Name: idx_notifications_recipient; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_notifications_recipient ON public.notifications USING btree (workspace_id, recipient_id, id);


--
-- Name: idx_notifications_task; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_notifications_task ON public.notifications USING btree (task_id);


--
-- Name: idx_oauth_codes_connection; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_oauth_codes_connection ON public.oauth_codes USING btree (connection_id);


--
-- Name: idx_oauth_connections_user_client; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_oauth_connections_user_client ON public.oauth_connections USING btree (user_id, client_id);


--
-- Name: idx_oauth_requests_expires; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_oauth_requests_expires ON public.oauth_requests USING btree (expires_at);


--
-- Name: idx_oauth_tokens_connection; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_oauth_tokens_connection ON public.oauth_tokens USING btree (connection_id);


--
-- Name: idx_outbox_seq; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_outbox_seq ON public.outbox USING btree (seq);


--
-- Name: idx_outbox_unsent; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_outbox_unsent ON public.outbox USING btree (seq) WHERE (sent_at IS NULL);


--
-- Name: idx_project_autofix_enabled_repo; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_project_autofix_enabled_repo ON public.project_autofix_settings USING btree (workspace_id, github_repository_id) WHERE enabled;


--
-- Name: idx_project_participants_lookup; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_project_participants_lookup ON public.project_participants USING btree (workspace_id, kind, participant_id);


--
-- Name: idx_project_work_repositories_repo; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_project_work_repositories_repo ON public.project_work_repositories USING btree (project_id, github_repository_id);


--
-- Name: idx_projects_workspace_key; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_projects_workspace_key ON public.projects USING btree (workspace_id, key);


--
-- Name: idx_projects_workspace_owner; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_projects_workspace_owner ON public.projects USING btree (workspace_id, owner_id);


--
-- Name: idx_property_definitions_project_name; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_property_definitions_project_name ON public.property_definitions USING btree (project_id, name) WHERE (project_id IS NOT NULL);


--
-- Name: idx_property_definitions_shared_name; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_property_definitions_shared_name ON public.property_definitions USING btree (workspace_id, name) WHERE (project_id IS NULL);


--
-- Name: idx_pull_requests_head; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_pull_requests_head ON public.pull_requests USING btree (workspace_id, repository_id, head_sha);


--
-- Name: idx_pull_requests_number; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_pull_requests_number ON public.pull_requests USING btree (workspace_id, repository_id, number);


--
-- Name: idx_rule_processed_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_rule_processed_at ON public.rule_processed USING btree (processed_at);


--
-- Name: idx_rule_runs_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_rule_runs_at ON public.rule_runs USING btree (at);


--
-- Name: idx_rule_runs_rule; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_rule_runs_rule ON public.rule_runs USING btree (rule_id);


--
-- Name: idx_rule_runs_task; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_rule_runs_task ON public.rule_runs USING btree (task_id);


--
-- Name: idx_rule_seeds_key; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_rule_seeds_key ON public.rule_seeds USING btree (seed_key);


--
-- Name: idx_rules_layer; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_rules_layer ON public.rules USING btree (workspace_id, project_id);


--
-- Name: idx_statuses_workspace_name; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_statuses_workspace_name ON public.statuses USING btree (workspace_id, name);


--
-- Name: idx_task_activities_task_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_task_activities_task_at ON public.task_activities USING btree (task_id, at);


--
-- Name: idx_task_aliases_task; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_task_aliases_task ON public.task_aliases USING btree (task_id);


--
-- Name: idx_task_assignees_assignee; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_task_assignees_assignee ON public.task_assignees USING btree (kind, assignee_id);


--
-- Name: idx_task_labels_label; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_task_labels_label ON public.task_labels USING btree (label_id);


--
-- Name: idx_task_pull_requests_pull_request; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_task_pull_requests_pull_request ON public.task_pull_requests USING btree (pull_request_id);


--
-- Name: idx_task_relations_pair; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_task_relations_pair ON public.task_relations USING btree (from_task_id, to_task_id, kind);


--
-- Name: idx_task_relations_to; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_task_relations_to ON public.task_relations USING btree (to_task_id);


--
-- Name: idx_task_subscriptions_user; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_task_subscriptions_user ON public.task_subscriptions USING btree (workspace_id, user_id);


--
-- Name: idx_tasks_issue; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_tasks_issue ON public.tasks USING btree (workspace_id, issue_repository_id, issue_number) WHERE (issue_repository_id IS NOT NULL);


--
-- Name: idx_tasks_parent; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_tasks_parent ON public.tasks USING btree (parent_id);


--
-- Name: idx_tasks_project_number; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_tasks_project_number ON public.tasks USING btree (project_id, number);


--
-- Name: idx_tasks_properties; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_tasks_properties ON public.tasks USING gin (properties jsonb_path_ops);


--
-- Name: idx_tasks_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_tasks_status ON public.tasks USING btree (status_id);


--
-- Name: idx_team_members_workspace_user; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_team_members_workspace_user ON public.team_members USING btree (workspace_id, user_id);


--
-- Name: idx_teams_workspace_name; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_teams_workspace_name ON public.teams USING btree (workspace_id, name);


--
-- Name: idx_users_auth_subject; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_users_auth_subject ON public.users USING btree (auth_subject);


--
-- Name: idx_users_verified_email; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_users_verified_email ON public.users USING btree (email) WHERE email_verified;


--
-- Name: idx_workspace_members_principal; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_workspace_members_principal ON public.workspace_members USING btree (principal_kind, principal_id);


--
-- PostgreSQL database dump complete
--

\unrestrict DYDWYYcUONe1cga2qApHTBtPjT0LmsFpiqbq7VzfKXep7ymojGMiPsQRxdnz47I

