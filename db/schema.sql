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


SET default_tablespace = '';

SET default_table_access_method = heap;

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
-- Name: schema_migrations; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.schema_migrations (
    version character varying(128) NOT NULL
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
    updated_at timestamp with time zone DEFAULT now()
);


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
    bounds jsonb,
    center jsonb,
    types public.track_type[],
    created_at timestamp with time zone DEFAULT now(),
    updated_at timestamp with time zone DEFAULT now()
);


--
-- Name: users; Type: TABLE; Schema: public; Owner: -
--

CREATE TABLE public.users (
    id uuid DEFAULT public.uuid_generate_v4() NOT NULL,
    firebase_auth_id text NOT NULL,
    first_name text NOT NULL,
    last_name text NOT NULL,
    birthday date,
    gender character varying(10),
    height_cm numeric(5,2),
    weight_kg numeric(5,2),
    created_at timestamp with time zone DEFAULT now(),
    updated_at timestamp with time zone DEFAULT now()
);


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
-- Name: schema_migrations schema_migrations_pkey; Type: CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.schema_migrations
    ADD CONSTRAINT schema_migrations_pkey PRIMARY KEY (version);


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
-- Name: idx_track_configs_track_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_track_configs_track_id ON public.track_configs USING btree (track_id);


--
-- Name: idx_users_firebase_auth_id; Type: INDEX; Schema: public; Owner: -
--

CREATE INDEX idx_users_firebase_auth_id ON public.users USING btree (firebase_auth_id);


--
-- Name: cars cars_user_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.cars
    ADD CONSTRAINT cars_user_id_fkey FOREIGN KEY (user_id) REFERENCES public.users(id) ON DELETE CASCADE;


--
-- Name: track_configs track_configs_track_id_fkey; Type: FK CONSTRAINT; Schema: public; Owner: -
--

ALTER TABLE ONLY public.track_configs
    ADD CONSTRAINT track_configs_track_id_fkey FOREIGN KEY (track_id) REFERENCES public.tracks(id) ON DELETE CASCADE;


--
-- PostgreSQL database dump complete
--


--
-- Dbmate schema migrations
--

INSERT INTO public.schema_migrations (version) VALUES
    ('20251018000000'),
    ('20251028053135');
