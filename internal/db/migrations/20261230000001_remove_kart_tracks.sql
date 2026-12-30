-- migrate:up

-- The seed tags these 49 tracks for cars, 48 of them for karts as well, but
-- they are kart tracks. Correct the tag, then take them, the 66 the seed already
-- tags kart-only, and the built-in layouts of both out of the catalog.
--
-- Soft-deleted, so sessions keep their track and it can be undone. Only
-- official rows: nothing a driver drew is touched.
--
-- deleted_at is a fixed time rather than NOW() so that the rollback can tell
-- the rows deleted here from any that were deleted before.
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

UPDATE tracks
SET deleted = true,
    deleted_at = '2026-12-30 00:00:00+00',
    updated_at = NOW()
WHERE official = true
  AND deleted = false
  AND id IN (
  -- Already tagged kart-only.
  '5ba9a164-88f6-49ac-bc7d-59560360635e', -- Action karting
  'aa5a24d7-ffbe-482c-b33c-55394f3082eb', -- Alexbay 500
  '6e0d9064-fe8b-43ad-9ca1-c1b6e1d13f2f', -- All star
  '57278cae-5f9f-4c2f-9921-1d08fca0b7f7', -- Arkansas motorsports park
  'b1148170-a8ed-4f24-b459-a471d8b3c005', -- Baja amusements
  '6c80b95d-ab75-4180-8ee2-fd1a1801fffd', -- Bakers creek
  'a878f666-8c58-4b0b-bdaa-623dc9b5330e', -- Batavia
  'df9d4f1e-43b7-48bf-8ef0-d4c7af27bf3b', -- Blue max
  'a95d4d05-f64e-4051-a5f0-7f455bd199f7', -- Bob bondurant
  '183d1f1e-a49b-4e8e-8493-c0fd49582b75', -- Carson go kart
  '9de1fc13-0d00-472c-b15f-c0e7dfda7551', -- Cedar creek
  '7795a1e7-a036-41e9-9114-0f25d6b65d37', -- Circleville
  '4f4199b5-4065-49b8-9b4a-71ccd612d496', -- Clubhouse
  'b6ad00b2-3684-43a1-be12-a3d3e8ec6886', -- Dallas Karting Complex
  'cdf643e5-a139-49e9-96cb-0388a370279c', -- Fast track amusements
  '552e360d-a2fb-4ffc-aed7-c46dd6c1fa23', -- Fremont
  'dde08f1e-d47e-4a97-b9ad-870a306df80a', -- Fresno Fair
  'eed7297b-d845-4477-88d9-6910a6574068', -- Gear Jammers
  '9bcd8f84-7df4-4bc0-82ba-873dafc11af4', -- Golf and stuff
  'ab766401-4a6a-4c67-af28-4e03a9cce70a', -- Gopro motorplex
  '4998dbaa-641b-4732-b74a-2faa473644d5', -- Grand old golf
  '6d52e50d-b89b-4ab6-9293-a5c8adbc0d70', -- Homestead
  '56966b64-6d41-4ab1-8075-d33b966a669d', -- Hyattsville
  'c6e8806c-747a-407d-b58e-c6bfa72eb665', -- IMI
  '5cde7d27-f9c7-47d6-9f44-ca9deb7a3a9d', -- Jim hall
  'a7853e56-c401-4dbb-b2df-df3aaf3ff6e0', -- JRP speedway
  'bd317ae5-f1d0-4681-ac7f-335933c6ec5b', -- Kartville peoria
  'ba8e0d18-8d2d-4b86-8986-a5ce48ee71af', -- Lake nepessing
  '38b61f7c-4182-46b7-b2bd-13f84579eb81', -- Lasertron
  '44bb2f48-bdb5-47c5-bba3-87d2b193fd92', -- McMinnville
  '17fe3de3-49af-484f-a67f-dc293606ce45', -- Michiana
  '4ae3468f-1481-4eed-8f12-ad1620091500', -- Midwest MKA
  'de2fbbb7-e967-4767-8519-3c2729ded406', -- Monterey bay
  'eef4d88e-c9ed-4126-8bb3-cd6bcd9d4363', -- Monticello
  '5e557413-4a53-414d-96df-d5eddc8991b9', -- Monticello Karting
  'efdd5f9c-604f-4802-ae1c-e939f95f8eef', -- MSR houston go-kart
  '6b04344e-4fdf-494f-acee-fa1245d2cc38', -- NNKC
  '9b790d00-50ff-4e35-a51a-21d8cc09df41', -- NOLA Motorsports go-kart
  'bba8be17-1200-4da2-8b9d-cae650c71538', -- Ocala
  'da2ed603-deaa-4f0a-b216-ef54618eb50b', -- Oklahoma
  'e5960a48-5d6c-48b6-ab8b-f7dafa4edb19', -- Oreville
  '3b46d5e3-fde0-42f5-9856-0b6fdf80d1ef', -- Palm Beach Kart Center
  '4d4d1e24-d522-4cf5-a3a8-c0b9ded97f94', -- Papio
  'f17eab55-c4d7-4e0b-81c7-163f15bd9f79', -- Pat's acres
  'bce760fb-ef57-4f73-b191-824a25f56a8c', -- Post road
  '9179a6df-4d1c-4817-b484-5a433e215dc2', -- Purdue Grand Prix
  '9297d489-2a61-4703-a2b7-80bc160f80f2', -- Puunene
  '3eabd152-9bca-4618-baff-e5df7bf7024d', -- Racecomplex
  'dcac7372-eb1e-44be-b598-b5bad36ee7cb', -- Santa Maria
  'b3276742-d763-4ed3-a48e-23e838bde744', -- SKUSA XVIII
  '9d8687fd-2285-49fa-b3a3-9590c60bc235', -- Sonny
  '7255a462-a878-4741-9c70-4c6bf7693417', -- Southern oregon
  '096279f8-ffc7-492c-919d-7a353b2ff342', -- Spokane
  'e386a4d3-ea85-4017-b885-041c499a7cab', -- Springridge
  '18538493-2e85-45c1-8c4c-26c59b16f354', -- Squealers
  '731e9eda-50de-47cb-b5e0-7cf7bf0d17c9', -- Staten island
  '2bad38f1-84de-43e2-850f-15daf748ca66', -- Stockholm
  'e5c4f121-d427-4c94-b875-67af28b06d8d', -- Sugar grove
  '435a98d0-a13e-40cc-8845-44abe9459d22', -- Sumas
  '4e3d7320-b5c5-4dcc-ac8b-17c4f842a0a9', -- TCKC tri-city
  '727d76dc-8b58-4aa8-8e8b-64f6dd6962b6', -- The track
  '4e842542-9a48-4e2f-b703-e80634956740', -- TNT
  'ac7c9302-c975-4e94-92e6-0891a1b51cec', -- Virginia
  '1f160dbc-2ed8-4dae-86c6-f999cd97a457', -- Waco
  'fcb5a124-aed9-4293-bd5a-93a030953555', -- Wyoming
  'ef7f2bad-3069-47e6-b7f7-57cdebd52d43', -- XPlex
  -- Retagged above.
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

UPDATE track_configs
SET deleted = true,
    deleted_at = '2026-12-30 00:00:00+00',
    updated_at = NOW()
WHERE official = true
  AND deleted = false
  AND track_id IN (
    SELECT id FROM tracks WHERE deleted_at = '2026-12-30 00:00:00+00'
  );

-- Road America is a car circuit with a kart track inside it, so only its four
-- kart layouts go.
UPDATE track_configs
SET deleted = true,
    deleted_at = '2026-12-30 00:00:00+00',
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
UPDATE tracks SET updated_at = NOW() WHERE id = '85e4ecc9-8f93-4b75-9428-2ec6b9a06afc';

-- migrate:down

UPDATE track_configs
SET deleted = false,
    deleted_at = NULL,
    updated_at = NOW()
WHERE deleted_at = '2026-12-30 00:00:00+00';

UPDATE tracks
SET deleted = false,
    deleted_at = NULL,
    updated_at = NOW()
WHERE deleted_at = '2026-12-30 00:00:00+00';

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

-- New York Race Complex
UPDATE tracks
SET track_type = 'car',
    types = ARRAY['car']::track_type[],
    updated_at = NOW()
WHERE official = true
  AND id = 'cec87c7e-5bce-4a80-823f-62ed5276ac47';

UPDATE tracks SET updated_at = NOW() WHERE id = '85e4ecc9-8f93-4b75-9428-2ec6b9a06afc';
