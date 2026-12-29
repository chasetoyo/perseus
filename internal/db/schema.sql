\restrict dbmate

-- Dumped from database version 17.9
-- Dumped by pg_dump version 18.3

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

--
-- Name: pg_trgm; Type: EXTENSION; Schema: -; Owner: -
--

CREATE EXTENSION IF NOT EXISTS pg_trgm WITH SCHEMA public;


--
-- Name: EXTENSION pg_trgm; Type: COMMENT; Schema: -; Owner: -
--

COMMENT ON EXTENSION pg_trgm IS 'text similarity measurement and index searching based on trigrams';


--
-- Name: uuid-ossp; Type: EXTENSION; Schema: -; Owner: -
--

CREATE EXTENSION IF NOT EXISTS "uuid-ossp" WITH SCHEMA public;


--
-- Name: EXTENSION "uuid-ossp"; Type: COMMENT; Schema: -; Owner: -
--

COMMENT ON EXTENSION "uuid-ossp" IS 'generate universally unique identifiers (UUIDs)';


--
-- Name: track_type; Type: TYPE; Schema: public; Owner: -
--

CREATE TYPE public.track_type AS ENUM (
    'car',
    'kart',
    'rc'
);


--
-- Name: track_corners_direction(jsonb); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.track_corners_direction(corners jsonb) RETURNS text
    LANGUAGE sql IMMUTABLE PARALLEL SAFE
    AS $$
    WITH pts AS (
        SELECT (e.v->>0)::float8 AS lat, (e.v->>1)::float8 AS lng, e.ord
        FROM jsonb_array_elements(
                 CASE WHEN jsonb_typeof(corners) = 'array' THEN corners ELSE '[]'::jsonb END
             ) WITH ORDINALITY AS e(v, ord)
        WHERE jsonb_typeof(e.v) = 'array'
          AND jsonb_array_length(e.v) = 2
          AND jsonb_typeof(e.v->0) = 'number'
          AND jsonb_typeof(e.v->1) = 'number'
    ), flat AS (
        SELECT lng * cos(radians(avg(lat) OVER ())) AS x, lat AS y, ord FROM pts
    ), edges AS (
        SELECT x * coalesce(lead(y) OVER w, first_value(y) OVER w)
             - coalesce(lead(x) OVER w, first_value(x) OVER w) * y AS cross_term
        FROM flat
        WINDOW w AS (ORDER BY ord)
    )
    SELECT CASE
        WHEN (SELECT count(*) FROM pts) < 3 THEN NULL
        WHEN sum(cross_term) > 0 THEN 'ccw'
        WHEN sum(cross_term) < 0 THEN 'cw'
    END
    FROM edges
$$;


--
-- Name: track_line_direction(jsonb); Type: FUNCTION; Schema: public; Owner: -
--

CREATE FUNCTION public.track_line_direction(line jsonb) RETURNS text
    LANGUAGE sql IMMUTABLE PARALLEL SAFE
    AS $$
    SELECT CASE WHEN (line->'closed') IS DISTINCT FROM 'false'::jsonb THEN
        public.track_corners_direction((
            SELECT jsonb_agg(jsonb_build_array(e.v->'lat', e.v->'lng') ORDER BY e.ord)
            FROM jsonb_array_elements(
                     CASE WHEN jsonb_typeof(line->'points') = 'array' THEN line->'points' ELSE '[]'::jsonb END
                 ) WITH ORDINALITY AS e(v, ord)
        ))
    END
$$;


SET default_tablespace = '';

SET default_table_access_method = heap;

--
-- Name: analysis_jobs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.analysis_jobs (
    id bigint NOT NULL,
    kind text NOT NULL,
    user_id uuid NOT NULL,
    session_id uuid,
    track_config_id uuid,
    from_day date,
    status text DEFAULT 'pending'::text NOT NULL,
    attempts smallint DEFAULT 0 NOT NULL,
    run_after timestamp with time zone DEFAULT now() NOT NULL,
    locked_until timestamp with time zone,
    last_error text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT analysis_jobs_check CHECK ((((kind = 'summarize_session'::text) AND (session_id IS NOT NULL)) OR ((kind = 'rescore_config'::text) AND (track_config_id IS NOT NULL)))),
    CONSTRAINT analysis_jobs_kind_check CHECK ((kind = ANY (ARRAY['summarize_session'::text, 'rescore_config'::text]))),
    CONSTRAINT analysis_jobs_status_check CHECK ((status = ANY (ARRAY['pending'::text, 'failed'::text])))
);


--
-- Name: analysis_jobs_id_seq; Type: SEQUENCE; Schema: public; Owner: -
--

CREATE SEQUENCE public.analysis_jobs_id_seq
    START WITH 1
    INCREMENT BY 1
    NO MINVALUE
    NO MAXVALUE
    CACHE 1;


--
-- Name: analysis_jobs_id_seq; Type: SEQUENCE OWNED BY; Schema: public; Owner: -
--

ALTER SEQUENCE public.analysis_jobs_id_seq OWNED BY public.analysis_jobs.id;


--
-- Name: backfill_chunks; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.backfill_chunks (
    session_id uuid NOT NULL,
    chunk_index integer NOT NULL,
    received_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: cars; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.cars (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    user_id uuid,
    make text NOT NULL,
    model text NOT NULL,
    year integer,
    vin text,
    nickname text,
    weight_kg numeric(6,2),
    horsepower integer,
    created_at timestamp with time zone DEFAULT now(),
    updated_at timestamp with time zone DEFAULT now()
);


--
-- Name: daily_lap_rollups; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.daily_lap_rollups (
    user_id uuid NOT NULL,
    track_config_id uuid NOT NULL,
    vehicle_id uuid,
    day date NOT NULL,
    best_lap_ms integer NOT NULL,
    best_lap_id uuid NOT NULL,
    best_session_id uuid NOT NULL,
    best_achieved_at timestamp with time zone NOT NULL,
    session_count integer NOT NULL,
    clean_lap_count integer NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT daily_lap_rollups_best_lap_ms_check CHECK ((best_lap_ms > 0))
);


--
-- Name: devices; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.devices (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    user_id uuid NOT NULL,
    device_type smallint NOT NULL,
    device_name text NOT NULL,
    mac_address text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT devices_device_type_check CHECK ((device_type = ANY (ARRAY[1, 2, 3])))
);


--
-- Name: driver_stats; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.driver_stats (
    user_id uuid NOT NULL,
    session_count integer NOT NULL,
    scored_session_count integer NOT NULL,
    distance_m double precision NOT NULL,
    driving_time_ms bigint NOT NULL,
    lap_count integer NOT NULL,
    track_count integer NOT NULL,
    layout_count integer NOT NULL,
    highest_score double precision,
    average_score double precision,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    tracks jsonb
);


--
-- Name: COLUMN driver_stats.driving_time_ms; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.driver_stats.driving_time_ms IS 'Time above the moving-speed floor. Time parked with the recorder on is not counted.';


--
-- Name: COLUMN driver_stats.lap_count; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.driver_stats.lap_count IS 'Laps finished at the line, clean or not, except the out-lap and invalid laps.';


--
-- Name: COLUMN driver_stats.tracks; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.driver_stats.tracks IS 'Totals per track, furthest driven first. No track_id is sessions with no track, such as free drives.';


--
-- Name: lap_corners; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.lap_corners (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    lap_id uuid NOT NULL,
    session_id uuid NOT NULL,
    corner_index smallint NOT NULL,
    apex_distance_m double precision,
    min_speed_mph double precision,
    entry_speed_mph double precision,
    exit_speed_mph double precision,
    brake_point_m double precision,
    max_brake_g double precision,
    max_lat_g double precision,
    exit_accel_time_ms integer,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: COLUMN lap_corners.brake_point_m; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.lap_corners.brake_point_m IS 'Metres before the apex where sustained braking began; larger is earlier. Requires accelerometer frame alignment.';


--
-- Name: lap_segments; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.lap_segments (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    lap_id uuid NOT NULL,
    session_id uuid NOT NULL,
    segment_index smallint NOT NULL,
    entry_offset_ms integer NOT NULL,
    duration_ms integer NOT NULL,
    entry_speed_mph double precision,
    min_speed_mph double precision,
    exit_speed_mph double precision,
    max_lat_g double precision,
    max_brake_g double precision,
    created_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: laps; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.laps (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    session_id uuid NOT NULL,
    lap_number integer NOT NULL,
    started_at timestamp with time zone NOT NULL,
    ended_at timestamp with time zone,
    duration_ms integer,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    quality text DEFAULT 'unclassified'::text NOT NULL,
    quality_reason text,
    quality_reason_code text,
    CONSTRAINT laps_quality_check CHECK ((quality = ANY (ARRAY['unclassified'::text, 'clean'::text, 'out'::text, 'in'::text, 'traffic'::text, 'incident'::text, 'invalid'::text])))
);


--
-- Name: personal_bests; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.personal_bests (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    user_id uuid NOT NULL,
    track_config_id uuid NOT NULL,
    vehicle_id uuid,
    lap_id uuid NOT NULL,
    session_id uuid NOT NULL,
    duration_ms integer NOT NULL,
    achieved_at timestamp with time zone NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT personal_bests_duration_ms_check CHECK ((duration_ms > 0))
);


--
-- Name: TABLE personal_bests; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON TABLE public.personal_bests IS 'Best clean lap per driver per track configuration per vehicle. Recomputed, not cascaded, when a session is deleted.';


--
-- Name: profile_photos; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.profile_photos (
    user_id uuid NOT NULL,
    data bytea NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: TABLE profile_photos; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON TABLE public.profile_photos IS 'One JPEG per driver. profiles.profile_photo_url is the path that serves it.';


--
-- Name: profiles; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.profiles (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    user_id uuid NOT NULL,
    first_name text DEFAULT ''::text NOT NULL,
    last_name text DEFAULT ''::text NOT NULL,
    username text NOT NULL,
    profile_photo_url text,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: schema_migrations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.schema_migrations (
    version character varying NOT NULL
);


--
-- Name: session_deletions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.session_deletions (
    session_id uuid NOT NULL,
    user_id uuid NOT NULL,
    deleted_at timestamp with time zone DEFAULT now() NOT NULL
);


--
-- Name: session_summaries; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.session_summaries (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    session_id uuid NOT NULL,
    best_lap_ms integer,
    avg_lap_ms integer,
    top_speed_mph double precision,
    lap_count integer,
    total_time_ms integer,
    top_accel_g double precision,
    sector_times_ms jsonb,
    score_consistency double precision,
    score_handling double precision,
    score_overall double precision,
    computed_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    score_version smallint DEFAULT 1 NOT NULL,
    score_reasons jsonb,
    theoretical_best_ms integer,
    clean_lap_count integer,
    segment_count smallint,
    segment_source text,
    score_pace double precision,
    score_control double precision,
    score_improvement double precision,
    score_confidence double precision,
    pace_reference_ms integer,
    pace_reference_source text,
    total_distance_m double precision,
    corner_count smallint,
    control_grip_score double precision,
    control_smooth_score double precision,
    score_execution double precision,
    duration_ms integer,
    avg_speed_mph double precision,
    trace_channels text[],
    max_lat_g double precision,
    max_long_g double precision,
    peak_g double precision,
    CONSTRAINT session_summaries_pace_reference_source_check CHECK (((pace_reference_source IS NULL) OR (pace_reference_source = ANY (ARRAY['personal_best_vehicle'::text, 'personal_best_scaled'::text])))),
    CONSTRAINT session_summaries_score_confidence_check CHECK (((score_confidence IS NULL) OR ((score_confidence >= (0)::double precision) AND (score_confidence <= (1)::double precision)))),
    CONSTRAINT session_summaries_segment_source_check CHECK (((segment_source IS NULL) OR (segment_source = ANY (ARRAY['split_lines'::text, 'corners'::text]))))
);


--
-- Name: COLUMN session_summaries.theoretical_best_ms; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.session_summaries.theoretical_best_ms IS 'Sum of the best clean-lap time in each segment. Null when segments are unavailable.';


--
-- Name: COLUMN session_summaries.score_confidence; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.session_summaries.score_confidence IS 'Geometric mean of clean-lap-count, GPS-accuracy and sample-rate confidence, 0-1. score_overall is null below the floor.';


--
-- Name: COLUMN session_summaries.pace_reference_source; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.session_summaries.pace_reference_source IS 'Which rung of the Pace reference ladder produced pace_reference_ms.';


--
-- Name: COLUMN session_summaries.control_grip_score; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.session_summaries.control_grip_score IS 'Grip-use half of score_control, 0-10. Null whenever score_control is.';


--
-- Name: COLUMN session_summaries.control_smooth_score; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.session_summaries.control_smooth_score IS 'Smoothness half of score_control, 0-10. Null whenever score_control is.';


--
-- Name: COLUMN session_summaries.score_execution; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.session_summaries.score_execution IS 'How close the best clean lap came to the theoretical best, 0-10. Null when there are too few clean laps or no segments.';


--
-- Name: COLUMN session_summaries.duration_ms; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.session_summaries.duration_ms IS 'Elapsed time from first to last sample. Present for free drives, which have no lap times.';


--
-- Name: COLUMN session_summaries.avg_speed_mph; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.session_summaries.avg_speed_mph IS 'Distance over time spent above the moving-speed floor.';


--
-- Name: COLUMN session_summaries.trace_channels; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.session_summaries.trace_channels IS 'Channel ids the trace endpoint can serve for the session: recorded built-ins, then obd:<key> sorted. Null on rows computed before it existed.';


--
-- Name: COLUMN session_summaries.max_lat_g; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.session_summaries.max_lat_g IS 'Peak lateral load in G while moving. Null when the accelerometer frame was not aligned.';


--
-- Name: COLUMN session_summaries.max_long_g; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.session_summaries.max_long_g IS 'Peak longitudinal load in G while moving, braking or accelerating. Null when the accelerometer frame was not aligned.';


--
-- Name: COLUMN session_summaries.peak_g; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.session_summaries.peak_g IS '95th-percentile combined lateral and longitudinal load in G while moving, gravity excluded. Null when there was no grip envelope.';


--
-- Name: sessions; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.sessions (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    user_id uuid NOT NULL,
    track_config_id uuid,
    status text NOT NULL,
    started_at timestamp with time zone NOT NULL,
    ended_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    deleted boolean DEFAULT false NOT NULL,
    deleted_at timestamp with time zone,
    upload_id text,
    vehicle_id uuid,
    session_type text DEFAULT 'circuit'::text NOT NULL,
    accel_rotation_rad double precision,
    accel_rotation_confidence double precision,
    summary_status text DEFAULT 'pending'::text NOT NULL,
    summary_attempts smallint DEFAULT 0 NOT NULL,
    accel_scale double precision,
    is_personal_best boolean DEFAULT false NOT NULL,
    CONSTRAINT sessions_session_type_check CHECK ((session_type = ANY (ARRAY['circuit'::text, 'hill_climb'::text, 'free_drive'::text, 'drag'::text]))),
    CONSTRAINT sessions_status_check CHECK ((status = ANY (ARRAY['staging'::text, 'active'::text, 'closed'::text, 'historical'::text]))),
    CONSTRAINT sessions_summary_status_check CHECK ((summary_status = ANY (ARRAY['pending'::text, 'processing'::text, 'ready'::text, 'failed'::text])))
);


--
-- Name: COLUMN sessions.accel_scale; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.sessions.accel_scale IS 'Factor the stored acceleration was multiplied by to put it in G. Null when it was recorded in G.';


--
-- Name: COLUMN sessions.is_personal_best; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.sessions.is_personal_best IS 'Whether this is the driver''s best session at its layout, in any vehicle. Every layout with a live session has exactly one: the one with the quickest clean lap, or the earliest session when none has a clean lap.';


--
-- Name: telemetry_samples; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.telemetry_samples (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    session_id uuid NOT NULL,
    lap_id uuid,
    elapsed_s double precision NOT NULL,
    lap_number integer,
    gps_update boolean DEFAULT false NOT NULL,
    gps_delay_s double precision DEFAULT 0 NOT NULL,
    accuracy_m double precision DEFAULT 0 NOT NULL,
    lat double precision DEFAULT 0 NOT NULL,
    lng double precision DEFAULT 0 NOT NULL,
    altitude_m double precision DEFAULT 0 NOT NULL,
    speed_mph double precision DEFAULT 0 NOT NULL,
    heading double precision DEFAULT 0 NOT NULL,
    accel_x double precision DEFAULT 0 NOT NULL,
    accel_y double precision DEFAULT 0 NOT NULL,
    accel_z double precision DEFAULT 0 NOT NULL,
    obd_update boolean DEFAULT false NOT NULL,
    obd jsonb,
    recorded_at timestamp with time zone NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    distance_m double precision
);


--
-- Name: track_configs; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.track_configs (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    track_id uuid NOT NULL,
    name text NOT NULL,
    is_default boolean DEFAULT false,
    official boolean DEFAULT false,
    deleted boolean DEFAULT false,
    bridge_to_gate boolean DEFAULT false,
    hill_climb boolean DEFAULT false,
    hill_climb_without_start boolean DEFAULT false,
    length_m real,
    start_line jsonb,
    split_lines jsonb,
    finish_line jsonb,
    corners jsonb,
    sample_driving_line jsonb,
    created_at timestamp with time zone DEFAULT now(),
    updated_at timestamp with time zone DEFAULT now(),
    created_by uuid,
    deleted_at timestamp with time zone,
    geometry_source text DEFAULT 'user'::text NOT NULL,
    geometry_verified_at timestamp with time zone,
    geometry_verified_by uuid,
    direction text GENERATED ALWAYS AS (
CASE
    WHEN (geometry_source = 'user'::text) THEN COALESCE(public.track_corners_direction(corners), public.track_line_direction(sample_driving_line))
    ELSE public.track_corners_direction(corners)
END) STORED,
    CONSTRAINT track_configs_direction_check CHECK ((direction = ANY (ARRAY['cw'::text, 'ccw'::text]))),
    CONSTRAINT track_configs_geometry_source_check CHECK ((geometry_source = ANY (ARRAY['seed'::text, 'osm'::text, 'derived'::text, 'user'::text])))
);


--
-- Name: COLUMN track_configs.direction; Type: COMMENT; Schema: public; Owner: -
--

COMMENT ON COLUMN public.track_configs.direction IS 'cw or ccw, derived from the order of corners, or from the outline of a user-made layout without them. Null when neither says.';


--
-- Name: tracks; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.tracks (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    name text NOT NULL,
    length_m integer,
    altitude_m integer,
    country text,
    official boolean DEFAULT false,
    track_type public.track_type,
    types public.track_type[],
    created_at timestamp with time zone DEFAULT now(),
    updated_at timestamp with time zone DEFAULT now(),
    bounds_north double precision,
    bounds_east double precision,
    bounds_south double precision,
    bounds_west double precision,
    center_lat double precision,
    center_lng double precision,
    user_id uuid,
    deleted boolean DEFAULT false NOT NULL,
    deleted_at timestamp with time zone
);


--
-- Name: users; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.users (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    firebase_auth_id text NOT NULL,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    deleted boolean DEFAULT false NOT NULL,
    deleted_at timestamp with time zone
);


--
-- Name: vehicles; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.vehicles (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    user_id uuid NOT NULL,
    name text NOT NULL,
    make text,
    model text,
    year smallint,
    horsepower integer,
    weight_lbs integer,
    other_modifications text,
    is_default boolean DEFAULT false NOT NULL,
    deleted boolean DEFAULT false NOT NULL,
    deleted_at timestamp with time zone,
    created_at timestamp with time zone DEFAULT now() NOT NULL,
    updated_at timestamp with time zone DEFAULT now() NOT NULL,
    CONSTRAINT vehicles_horsepower_check CHECK (((horsepower IS NULL) OR ((horsepower >= 0) AND (horsepower <= 5000)))),
    CONSTRAINT vehicles_weight_lbs_check CHECK (((weight_lbs IS NULL) OR ((weight_lbs >= 0) AND (weight_lbs <= 100000)))),
    CONSTRAINT vehicles_year_check CHECK (((year IS NULL) OR ((year >= 1885) AND (year <= 2100))))
);


--
-- Name: analysis_jobs id; Type: DEFAULT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.analysis_jobs ALTER COLUMN id SET DEFAULT nextval('public.analysis_jobs_id_seq'::regclass);


--
-- Name: analysis_jobs analysis_jobs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.analysis_jobs
    ADD CONSTRAINT analysis_jobs_pkey PRIMARY KEY (id);


--
-- Name: backfill_chunks backfill_chunks_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.backfill_chunks
    ADD CONSTRAINT backfill_chunks_pkey PRIMARY KEY (session_id, chunk_index);


--
-- Name: cars cars_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.cars
    ADD CONSTRAINT cars_pkey PRIMARY KEY (id);


--
-- Name: cars cars_vin_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.cars
    ADD CONSTRAINT cars_vin_key UNIQUE (vin);


--
-- Name: daily_lap_rollups daily_lap_rollups_user_id_track_config_id_vehicle_id_day_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.daily_lap_rollups
    ADD CONSTRAINT daily_lap_rollups_user_id_track_config_id_vehicle_id_day_key UNIQUE NULLS NOT DISTINCT (user_id, track_config_id, vehicle_id, day);


--
-- Name: devices devices_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.devices
    ADD CONSTRAINT devices_pkey PRIMARY KEY (id);


--
-- Name: driver_stats driver_stats_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.driver_stats
    ADD CONSTRAINT driver_stats_pkey PRIMARY KEY (user_id);


--
-- Name: lap_corners lap_corners_lap_id_corner_index_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.lap_corners
    ADD CONSTRAINT lap_corners_lap_id_corner_index_key UNIQUE (lap_id, corner_index);


--
-- Name: lap_corners lap_corners_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.lap_corners
    ADD CONSTRAINT lap_corners_pkey PRIMARY KEY (id);


--
-- Name: lap_segments lap_segments_lap_id_segment_index_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.lap_segments
    ADD CONSTRAINT lap_segments_lap_id_segment_index_key UNIQUE (lap_id, segment_index);


--
-- Name: lap_segments lap_segments_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.lap_segments
    ADD CONSTRAINT lap_segments_pkey PRIMARY KEY (id);


--
-- Name: laps laps_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.laps
    ADD CONSTRAINT laps_pkey PRIMARY KEY (id);


--
-- Name: laps laps_session_id_lap_number_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.laps
    ADD CONSTRAINT laps_session_id_lap_number_key UNIQUE (session_id, lap_number);


--
-- Name: personal_bests personal_bests_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.personal_bests
    ADD CONSTRAINT personal_bests_pkey PRIMARY KEY (id);


--
-- Name: personal_bests personal_bests_user_id_track_config_id_vehicle_id_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.personal_bests
    ADD CONSTRAINT personal_bests_user_id_track_config_id_vehicle_id_key UNIQUE NULLS NOT DISTINCT (user_id, track_config_id, vehicle_id);


--
-- Name: profile_photos profile_photos_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.profile_photos
    ADD CONSTRAINT profile_photos_pkey PRIMARY KEY (user_id);


--
-- Name: profiles profiles_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.profiles
    ADD CONSTRAINT profiles_pkey PRIMARY KEY (id);


--
-- Name: profiles profiles_user_id_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.profiles
    ADD CONSTRAINT profiles_user_id_key UNIQUE (user_id);


--
-- Name: profiles profiles_username_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.profiles
    ADD CONSTRAINT profiles_username_key UNIQUE (username);


--
-- Name: schema_migrations schema_migrations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.schema_migrations
    ADD CONSTRAINT schema_migrations_pkey PRIMARY KEY (version);


--
-- Name: session_deletions session_deletions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.session_deletions
    ADD CONSTRAINT session_deletions_pkey PRIMARY KEY (session_id);


--
-- Name: session_summaries session_summaries_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.session_summaries
    ADD CONSTRAINT session_summaries_pkey PRIMARY KEY (id);


--
-- Name: session_summaries session_summaries_session_id_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.session_summaries
    ADD CONSTRAINT session_summaries_session_id_key UNIQUE (session_id);


--
-- Name: sessions sessions_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sessions
    ADD CONSTRAINT sessions_pkey PRIMARY KEY (id);


--
-- Name: telemetry_samples telemetry_samples_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.telemetry_samples
    ADD CONSTRAINT telemetry_samples_pkey PRIMARY KEY (id);


--
-- Name: track_configs track_configs_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.track_configs
    ADD CONSTRAINT track_configs_pkey PRIMARY KEY (id);


--
-- Name: track_configs track_configs_track_id_name_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.track_configs
    ADD CONSTRAINT track_configs_track_id_name_key UNIQUE (track_id, name);


--
-- Name: tracks tracks_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.tracks
    ADD CONSTRAINT tracks_pkey PRIMARY KEY (id);


--
-- Name: users users_firebase_auth_id_key; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.users
    ADD CONSTRAINT users_firebase_auth_id_key UNIQUE (firebase_auth_id);


--
-- Name: users users_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.users
    ADD CONSTRAINT users_pkey PRIMARY KEY (id);


--
-- Name: vehicles vehicles_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.vehicles
    ADD CONSTRAINT vehicles_pkey PRIMARY KEY (id);


--
-- Name: analysis_jobs_due; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX analysis_jobs_due ON public.analysis_jobs USING btree (run_after) WHERE (status = 'pending'::text);


--
-- Name: analysis_jobs_one_rescore; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX analysis_jobs_one_rescore ON public.analysis_jobs USING btree (user_id, track_config_id) WHERE ((kind = 'rescore_config'::text) AND (status = 'pending'::text));


--
-- Name: analysis_jobs_one_summary; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX analysis_jobs_one_summary ON public.analysis_jobs USING btree (session_id) WHERE ((kind = 'summarize_session'::text) AND (status = 'pending'::text));


--
-- Name: idx_devices_mac_address; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_devices_mac_address ON public.devices USING btree (mac_address);


--
-- Name: idx_devices_user_gps; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_devices_user_gps ON public.devices USING btree (user_id) WHERE (device_type = ANY (ARRAY[1, 3]));


--
-- Name: idx_devices_user_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_devices_user_id ON public.devices USING btree (user_id);


--
-- Name: idx_devices_user_type; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_devices_user_type ON public.devices USING btree (user_id, device_type);


--
-- Name: idx_lap_corners_session; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_lap_corners_session ON public.lap_corners USING btree (session_id, corner_index);


--
-- Name: idx_lap_segments_session; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_lap_segments_session ON public.lap_segments USING btree (session_id, segment_index);


--
-- Name: idx_laps_session_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_laps_session_id ON public.laps USING btree (session_id);


--
-- Name: idx_laps_session_quality; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_laps_session_quality ON public.laps USING btree (session_id, quality);


--
-- Name: idx_personal_bests_config; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_personal_bests_config ON public.personal_bests USING btree (user_id, track_config_id);


--
-- Name: idx_personal_bests_session; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_personal_bests_session ON public.personal_bests USING btree (session_id);


--
-- Name: idx_personal_bests_user; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_personal_bests_user ON public.personal_bests USING btree (user_id, achieved_at DESC);


--
-- Name: idx_profiles_user_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_profiles_user_id ON public.profiles USING btree (user_id);


--
-- Name: idx_sessions_track_config_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_sessions_track_config_id ON public.sessions USING btree (track_config_id) WHERE ((deleted = false) AND (track_config_id IS NOT NULL));


--
-- Name: idx_sessions_user_config_started; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_sessions_user_config_started ON public.sessions USING btree (user_id, track_config_id, started_at) WHERE (deleted = false);


--
-- Name: idx_sessions_user_session_type; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_sessions_user_session_type ON public.sessions USING btree (user_id, session_type);


--
-- Name: idx_sessions_user_started; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_sessions_user_started ON public.sessions USING btree (user_id, started_at DESC) WHERE (deleted = false);


--
-- Name: idx_sessions_user_status; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_sessions_user_status ON public.sessions USING btree (user_id, status);


--
-- Name: idx_sessions_user_updated; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_sessions_user_updated ON public.sessions USING btree (user_id, updated_at, id);


--
-- Name: idx_sessions_user_upload_id; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_sessions_user_upload_id ON public.sessions USING btree (user_id, upload_id) WHERE ((upload_id IS NOT NULL) AND (deleted = false));


--
-- Name: idx_sessions_vehicle_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_sessions_vehicle_id ON public.sessions USING btree (vehicle_id) WHERE (vehicle_id IS NOT NULL);


--
-- Name: idx_telemetry_session_lap_elapsed; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_telemetry_session_lap_elapsed ON public.telemetry_samples USING btree (session_id, lap_number, elapsed_s);


--
-- Name: idx_track_configs_geometry_source; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_track_configs_geometry_source ON public.track_configs USING btree (geometry_source) WHERE (deleted = false);


--
-- Name: idx_track_configs_track_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_track_configs_track_id ON public.track_configs USING btree (track_id);


--
-- Name: idx_tracks_bounds_east; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_tracks_bounds_east ON public.tracks USING btree (bounds_east);


--
-- Name: idx_tracks_bounds_north; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_tracks_bounds_north ON public.tracks USING btree (bounds_north);


--
-- Name: idx_tracks_bounds_south; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_tracks_bounds_south ON public.tracks USING btree (bounds_south);


--
-- Name: idx_tracks_bounds_west; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_tracks_bounds_west ON public.tracks USING btree (bounds_west);


--
-- Name: idx_tracks_country; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_tracks_country ON public.tracks USING btree (country);


--
-- Name: idx_tracks_name_trgm; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_tracks_name_trgm ON public.tracks USING gin (name public.gin_trgm_ops);


--
-- Name: idx_tracks_official; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_tracks_official ON public.tracks USING btree (official);


--
-- Name: idx_tracks_user_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_tracks_user_id ON public.tracks USING btree (user_id);


--
-- Name: idx_users_firebase_auth_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_users_firebase_auth_id ON public.users USING btree (firebase_auth_id);


--
-- Name: idx_vehicles_user_default; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_vehicles_user_default ON public.vehicles USING btree (user_id) WHERE (is_default AND (deleted = false));


--
-- Name: idx_vehicles_user_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_vehicles_user_id ON public.vehicles USING btree (user_id) WHERE (deleted = false);


--
-- Name: idx_vehicles_user_name; Type: INDEX; Schema: public; Owner: -
--

CREATE UNIQUE INDEX idx_vehicles_user_name ON public.vehicles USING btree (user_id, name) WHERE (deleted = false);


--
-- Name: session_deletions_deleted_at; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX session_deletions_deleted_at ON public.session_deletions USING btree (deleted_at);


--
-- Name: session_deletions_user_deleted; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX session_deletions_user_deleted ON public.session_deletions USING btree (user_id, deleted_at);


--
-- Name: analysis_jobs analysis_jobs_session_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.analysis_jobs
    ADD CONSTRAINT analysis_jobs_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.sessions(id) ON DELETE CASCADE;


--
-- Name: analysis_jobs analysis_jobs_track_config_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.analysis_jobs
    ADD CONSTRAINT analysis_jobs_track_config_id_fkey FOREIGN KEY (track_config_id) REFERENCES public.track_configs(id) ON DELETE CASCADE;


--
-- Name: analysis_jobs analysis_jobs_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.analysis_jobs
    ADD CONSTRAINT analysis_jobs_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: backfill_chunks backfill_chunks_session_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.backfill_chunks
    ADD CONSTRAINT backfill_chunks_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.sessions(id) ON DELETE CASCADE;


--
-- Name: cars cars_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.cars
    ADD CONSTRAINT cars_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: daily_lap_rollups daily_lap_rollups_best_lap_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.daily_lap_rollups
    ADD CONSTRAINT daily_lap_rollups_best_lap_id_fkey FOREIGN KEY (best_lap_id) REFERENCES public.laps(id) ON DELETE CASCADE;


--
-- Name: daily_lap_rollups daily_lap_rollups_best_session_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.daily_lap_rollups
    ADD CONSTRAINT daily_lap_rollups_best_session_id_fkey FOREIGN KEY (best_session_id) REFERENCES public.sessions(id) ON DELETE CASCADE;


--
-- Name: daily_lap_rollups daily_lap_rollups_track_config_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.daily_lap_rollups
    ADD CONSTRAINT daily_lap_rollups_track_config_id_fkey FOREIGN KEY (track_config_id) REFERENCES public.track_configs(id) ON DELETE CASCADE;


--
-- Name: daily_lap_rollups daily_lap_rollups_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.daily_lap_rollups
    ADD CONSTRAINT daily_lap_rollups_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: daily_lap_rollups daily_lap_rollups_vehicle_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.daily_lap_rollups
    ADD CONSTRAINT daily_lap_rollups_vehicle_id_fkey FOREIGN KEY (vehicle_id) REFERENCES public.vehicles(id) ON DELETE CASCADE;


--
-- Name: devices devices_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.devices
    ADD CONSTRAINT devices_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: driver_stats driver_stats_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.driver_stats
    ADD CONSTRAINT driver_stats_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: lap_corners lap_corners_lap_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.lap_corners
    ADD CONSTRAINT lap_corners_lap_id_fkey FOREIGN KEY (lap_id) REFERENCES public.laps(id) ON DELETE CASCADE;


--
-- Name: lap_corners lap_corners_session_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.lap_corners
    ADD CONSTRAINT lap_corners_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.sessions(id) ON DELETE CASCADE;


--
-- Name: lap_segments lap_segments_lap_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.lap_segments
    ADD CONSTRAINT lap_segments_lap_id_fkey FOREIGN KEY (lap_id) REFERENCES public.laps(id) ON DELETE CASCADE;


--
-- Name: lap_segments lap_segments_session_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.lap_segments
    ADD CONSTRAINT lap_segments_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.sessions(id) ON DELETE CASCADE;


--
-- Name: laps laps_session_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.laps
    ADD CONSTRAINT laps_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.sessions(id) ON DELETE CASCADE;


--
-- Name: personal_bests personal_bests_lap_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.personal_bests
    ADD CONSTRAINT personal_bests_lap_id_fkey FOREIGN KEY (lap_id) REFERENCES public.laps(id) ON DELETE CASCADE;


--
-- Name: personal_bests personal_bests_session_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.personal_bests
    ADD CONSTRAINT personal_bests_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.sessions(id) ON DELETE CASCADE;


--
-- Name: personal_bests personal_bests_track_config_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.personal_bests
    ADD CONSTRAINT personal_bests_track_config_id_fkey FOREIGN KEY (track_config_id) REFERENCES public.track_configs(id) ON DELETE CASCADE;


--
-- Name: personal_bests personal_bests_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.personal_bests
    ADD CONSTRAINT personal_bests_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: personal_bests personal_bests_vehicle_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.personal_bests
    ADD CONSTRAINT personal_bests_vehicle_id_fkey FOREIGN KEY (vehicle_id) REFERENCES public.vehicles(id) ON DELETE CASCADE;


--
-- Name: profile_photos profile_photos_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.profile_photos
    ADD CONSTRAINT profile_photos_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.profiles(user_id) ON DELETE CASCADE;


--
-- Name: profiles profiles_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.profiles
    ADD CONSTRAINT profiles_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: session_summaries session_summaries_session_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.session_summaries
    ADD CONSTRAINT session_summaries_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.sessions(id) ON DELETE CASCADE;


--
-- Name: sessions sessions_track_config_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sessions
    ADD CONSTRAINT sessions_track_config_id_fkey FOREIGN KEY (track_config_id) REFERENCES public.track_configs(id) ON DELETE SET NULL;


--
-- Name: sessions sessions_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sessions
    ADD CONSTRAINT sessions_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: sessions sessions_vehicle_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.sessions
    ADD CONSTRAINT sessions_vehicle_id_fkey FOREIGN KEY (vehicle_id) REFERENCES public.vehicles(id) ON DELETE SET NULL;


--
-- Name: telemetry_samples telemetry_samples_lap_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.telemetry_samples
    ADD CONSTRAINT telemetry_samples_lap_id_fkey FOREIGN KEY (lap_id) REFERENCES public.laps(id) ON DELETE SET NULL;


--
-- Name: telemetry_samples telemetry_samples_session_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.telemetry_samples
    ADD CONSTRAINT telemetry_samples_session_id_fkey FOREIGN KEY (session_id) REFERENCES public.sessions(id) ON DELETE CASCADE;


--
-- Name: track_configs track_configs_created_by_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.track_configs
    ADD CONSTRAINT track_configs_created_by_fkey FOREIGN KEY (created_by) REFERENCES public.users(id) ON DELETE SET NULL;


--
-- Name: track_configs track_configs_track_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.track_configs
    ADD CONSTRAINT track_configs_track_id_fkey FOREIGN KEY (track_id) REFERENCES public.tracks(id) ON DELETE CASCADE;


--
-- Name: tracks tracks_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.tracks
    ADD CONSTRAINT tracks_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE SET NULL;


--
-- Name: vehicles vehicles_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.vehicles
    ADD CONSTRAINT vehicles_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- PostgreSQL database dump complete
--

\unrestrict dbmate


--
-- Dbmate schema migrations
--

INSERT INTO public.schema_migrations (version) VALUES
    ('20251018000000'),
    ('20251028053135'),
    ('20260402000001'),
    ('20260402000002'),
    ('20260404000001'),
    ('20260406000001'),
    ('20260406000002'),
    ('20260418000000'),
    ('20260606000001'),
    ('20260728000001'),
    ('20260729000001'),
    ('20260801000001'),
    ('20260802000001'),
    ('20260802000002'),
    ('20260802000003'),
    ('20260809000001'),
    ('20260829000001'),
    ('20260830000001'),
    ('20260831000001'),
    ('20260831000002'),
    ('20260901000001'),
    ('20260901000002'),
    ('20260901000003'),
    ('20260906000001'),
    ('20261214000001'),
    ('20261215000001'),
    ('20261215000002'),
    ('20261215000003'),
    ('20261217000001'),
    ('20261218000001'),
    ('20261219000001'),
    ('20261220000001'),
    ('20261221000001'),
    ('20261222000001'),
    ('20261222000002'),
    ('20261222000003'),
    ('20261222000004'),
    ('20261222000005'),
    ('20261222000006'),
    ('20261222000007'),
    ('20261222000008'),
    ('20261222000009'),
    ('20261222000010'),
    ('20261223000001'),
    ('20261223000002'),
    ('20261223000003'),
    ('20261223000004'),
    ('20261225000001'),
    ('20261225000002'),
    ('20261227000001'),
    ('20261228000001'),
    ('20261228000002'),
    ('20261229000001'),
    ('20261229000002');
