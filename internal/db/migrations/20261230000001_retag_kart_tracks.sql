-- migrate:up

-- The seed tags these 49 tracks for cars, 48 of them for karts as well, but
-- they are kart tracks. The app asks for the catalog with exclude_kart_only, so
-- correcting the tag is what takes them out of it.
--
-- Retagged, not deleted, so sessions keep their track and it can be undone.
-- Only official rows: nothing a driver drew is touched. updated_at moves
-- because clients sync on it.
UPDATE tracks
SET track_type = 'kart',
    types = ARRAY['kart']::track_type[],
    updated_at = NOW()
WHERE official = true
  AND id IN (
  'bcb3a136-c0ad-4938-924b-290b9898f5f0', -- 61 Kart Way
  'ccca741e-602a-4b26-843f-45fbe8a4be17', -- Apex
  '46732540-5ea9-4c26-b7c9-a2f3da5651dc', -- Atlanta Motorsports Park Kart
  '721e8dd8-3a06-429f-8171-bd6f3422a05a', -- Badger kart club
  'd71b157a-2d23-4a5e-a500-e17d3414bda6', -- Bushnell Motorsports Park
  '6d2613ab-5642-4425-b618-d8f902d2d9f5', -- Buttonwillow
  '5f49b678-efc6-4b65-8331-e32a23d8a698', -- Calspeed
  '4774a78e-ba24-4b2c-8c3a-e2842b979db0', -- Carolina
  'b7123695-2799-4395-a1b8-faa4ad73ed9c', -- Charlotte Motor Speedway Karting
  '9080a28e-5eaa-4d7e-8c1c-cc5005edd59f', -- Cherry valley
  '955d0929-fd38-4383-8d0c-a77ecd415f71', -- COTA karting
  'b8220fd7-36f2-4da7-a636-979df6b69bc4', -- East lansing
  'faee79c9-c2c8-4d7e-a832-153f916bb02f', -- G&J
  '16bf0a97-e5ee-4d01-9d51-f9a93e4fb345', -- Genesee valley
  '6aaf7283-fcd6-402f-aaea-f5f46bd3a51b', -- Grand junction
  '4616970d-d18a-4419-9814-de923ecf088e', -- Gulf coast
  'c3b2863f-0f93-4f48-beb8-8b44c9943ed3', -- Hill country
  '1ee794f0-ee8a-491d-911b-66c67c71d608', -- Kart Circuit Autobahn
  'e450064b-967b-4d60-a503-b26b36e74ad4', -- Kart Idaho
  '9b2f9204-bf5e-4b71-87bb-33bba425a396', -- KartMoto
  'a13ba61e-455b-41b0-9cb6-a5f6131d77e3', -- Kinsmen
  'e6cc78c5-0ad0-432b-a23b-6daf87406b51', -- Lamar county
  '97999ce7-8c91-4a3e-ac15-683d6d2036c4', -- Midstate
  '79553e5b-4129-42db-a4dc-fbf4e7cc346b', -- New Castle
  '6e517563-2786-42ef-bd06-e3b2fccc2d55', -- New Jersey Motorsports Park small
  'cec87c7e-5bce-4a80-823f-62ed5276ac47', -- New York Race Complex
  '1d0504ad-e73b-45f5-bc81-4e8d7da9e992', -- Nicholson
  '9145fb7e-2dbd-4a8f-b28c-c9a250c0b4dd', -- North florida kart club
  '1e39146e-de2b-4176-b047-3a83f6c8b914', -- Norway Motorsports Park
  '9a60b40b-033d-445f-9af8-81de892ecdee', -- NTK
  'b20667db-0f7a-4d6f-a7a2-2e7a54a9b9ee', -- Oakland Valley Race Park
  '755d1796-c764-4188-a23d-7494c9d3321f', -- Orlando Kart Center
  '89608a09-0379-4170-a256-fc7a4a4f4374', -- PGP
  '8cbd3403-8afb-4fee-b5e4-bc42cd1ba6e3', -- Phoenix Kart Racing PKRA
  '05eb101e-ea2f-4f6b-9e0d-c1bc239f6e4d', -- Puget sound
  'dbcbd82d-829d-4b78-af6d-2e18a918a310', -- Racing Xperience
  '82ffbb08-4517-4da8-b934-cdeb855b4fa2', -- Sandy hook
  '8018d0dc-71f3-418c-ab07-68bc1b714e1e', -- SLKA
  'ae5011fd-8b66-41cf-b8e5-cc5d2eaeb249', -- Snake river
  '074d0a1b-f31e-491f-9fba-724ff6d60adf', -- Sonoma
  '7c4810a1-40d4-4399-bcb9-e12d742bfeff', -- Stockton
  '0229894a-0fc0-44a7-83dd-3fd9fea00ed0', -- Sugar river
  '96af6e91-2cf6-4da5-9eb2-e784214de2da', -- T4 KartPlex
  'd73e4db0-99b1-4fe1-81cc-b309e706fd50', -- The Ridge go-kart
  'b0004c64-3936-4b0a-ad25-ed577620ff7b', -- Thompson Kart Raceway
  '676795be-74a7-4453-a0ca-71bccbf38c0c', -- Utah Motorsport Karting
  'f7ded459-e950-465f-aa3d-2e9067793cfa', -- Whiteland Raceway
  'cfc5f5e1-7b28-4bf8-a5c0-ae208f003e38', -- Willow springs
  'a8acd0e5-9dc2-4403-a8b5-13f2b1fe74d0' -- Wilson Circuit
);

-- Road America is a car circuit with a kart track inside it. Types belong to a
-- track, not a layout, so its four kart layouts are soft-deleted instead.
UPDATE track_configs
SET deleted = true,
    deleted_at = NOW(),
    updated_at = NOW()
WHERE official = true
  AND deleted = false
  AND id IN (
  '5bcab501-df9d-42ff-b865-2d6dbb54383b', -- Karting Course A
  '875a59fa-a3b9-4f5f-9ad6-2986b6e7970e', -- Karting Course B
  'c171be78-f067-4c53-99ac-faaf2b104da3', -- Karting Course C
  '31ccd9c1-bab9-42d6-aaa1-3bc519624280' -- Karting Course D
);

-- A layout change only reaches a syncing client through its track.
UPDATE tracks
SET updated_at = NOW()
WHERE id = '85e4ecc9-8f93-4b75-9428-2ec6b9a06afc'; -- Road America

-- migrate:down

UPDATE tracks
SET track_type = 'car',
    types = ARRAY['car', 'kart']::track_type[],
    updated_at = NOW()
WHERE official = true
  AND id IN (
  'bcb3a136-c0ad-4938-924b-290b9898f5f0', -- 61 Kart Way
  'ccca741e-602a-4b26-843f-45fbe8a4be17', -- Apex
  '46732540-5ea9-4c26-b7c9-a2f3da5651dc', -- Atlanta Motorsports Park Kart
  '721e8dd8-3a06-429f-8171-bd6f3422a05a', -- Badger kart club
  'd71b157a-2d23-4a5e-a500-e17d3414bda6', -- Bushnell Motorsports Park
  '6d2613ab-5642-4425-b618-d8f902d2d9f5', -- Buttonwillow
  '5f49b678-efc6-4b65-8331-e32a23d8a698', -- Calspeed
  '4774a78e-ba24-4b2c-8c3a-e2842b979db0', -- Carolina
  'b7123695-2799-4395-a1b8-faa4ad73ed9c', -- Charlotte Motor Speedway Karting
  '9080a28e-5eaa-4d7e-8c1c-cc5005edd59f', -- Cherry valley
  '955d0929-fd38-4383-8d0c-a77ecd415f71', -- COTA karting
  'b8220fd7-36f2-4da7-a636-979df6b69bc4', -- East lansing
  'faee79c9-c2c8-4d7e-a832-153f916bb02f', -- G&J
  '16bf0a97-e5ee-4d01-9d51-f9a93e4fb345', -- Genesee valley
  '6aaf7283-fcd6-402f-aaea-f5f46bd3a51b', -- Grand junction
  '4616970d-d18a-4419-9814-de923ecf088e', -- Gulf coast
  'c3b2863f-0f93-4f48-beb8-8b44c9943ed3', -- Hill country
  '1ee794f0-ee8a-491d-911b-66c67c71d608', -- Kart Circuit Autobahn
  'e450064b-967b-4d60-a503-b26b36e74ad4', -- Kart Idaho
  '9b2f9204-bf5e-4b71-87bb-33bba425a396', -- KartMoto
  'a13ba61e-455b-41b0-9cb6-a5f6131d77e3', -- Kinsmen
  'e6cc78c5-0ad0-432b-a23b-6daf87406b51', -- Lamar county
  '97999ce7-8c91-4a3e-ac15-683d6d2036c4', -- Midstate
  '79553e5b-4129-42db-a4dc-fbf4e7cc346b', -- New Castle
  '6e517563-2786-42ef-bd06-e3b2fccc2d55', -- New Jersey Motorsports Park small
  '1d0504ad-e73b-45f5-bc81-4e8d7da9e992', -- Nicholson
  '9145fb7e-2dbd-4a8f-b28c-c9a250c0b4dd', -- North florida kart club
  '1e39146e-de2b-4176-b047-3a83f6c8b914', -- Norway Motorsports Park
  '9a60b40b-033d-445f-9af8-81de892ecdee', -- NTK
  'b20667db-0f7a-4d6f-a7a2-2e7a54a9b9ee', -- Oakland Valley Race Park
  '755d1796-c764-4188-a23d-7494c9d3321f', -- Orlando Kart Center
  '89608a09-0379-4170-a256-fc7a4a4f4374', -- PGP
  '8cbd3403-8afb-4fee-b5e4-bc42cd1ba6e3', -- Phoenix Kart Racing PKRA
  '05eb101e-ea2f-4f6b-9e0d-c1bc239f6e4d', -- Puget sound
  'dbcbd82d-829d-4b78-af6d-2e18a918a310', -- Racing Xperience
  '82ffbb08-4517-4da8-b934-cdeb855b4fa2', -- Sandy hook
  '8018d0dc-71f3-418c-ab07-68bc1b714e1e', -- SLKA
  'ae5011fd-8b66-41cf-b8e5-cc5d2eaeb249', -- Snake river
  '074d0a1b-f31e-491f-9fba-724ff6d60adf', -- Sonoma
  '7c4810a1-40d4-4399-bcb9-e12d742bfeff', -- Stockton
  '0229894a-0fc0-44a7-83dd-3fd9fea00ed0', -- Sugar river
  '96af6e91-2cf6-4da5-9eb2-e784214de2da', -- T4 KartPlex
  'd73e4db0-99b1-4fe1-81cc-b309e706fd50', -- The Ridge go-kart
  'b0004c64-3936-4b0a-ad25-ed577620ff7b', -- Thompson Kart Raceway
  '676795be-74a7-4453-a0ca-71bccbf38c0c', -- Utah Motorsport Karting
  'f7ded459-e950-465f-aa3d-2e9067793cfa', -- Whiteland Raceway
  'cfc5f5e1-7b28-4bf8-a5c0-ae208f003e38', -- Willow springs
  'a8acd0e5-9dc2-4403-a8b5-13f2b1fe74d0' -- Wilson Circuit
);

UPDATE tracks
SET track_type = 'car',
    types = ARRAY['car']::track_type[],
    updated_at = NOW()
WHERE official = true
  AND id = 'cec87c7e-5bce-4a80-823f-62ed5276ac47'; -- New York Race Complex

UPDATE track_configs
SET deleted = false,
    deleted_at = NULL,
    updated_at = NOW()
WHERE official = true
  AND id IN (
  '5bcab501-df9d-42ff-b865-2d6dbb54383b', -- Karting Course A
  '875a59fa-a3b9-4f5f-9ad6-2986b6e7970e', -- Karting Course B
  'c171be78-f067-4c53-99ac-faaf2b104da3', -- Karting Course C
  '31ccd9c1-bab9-42d6-aaa1-3bc519624280' -- Karting Course D
);

UPDATE tracks
SET updated_at = NOW()
WHERE id = '85e4ecc9-8f93-4b75-9428-2ec6b9a06afc'; -- Road America
