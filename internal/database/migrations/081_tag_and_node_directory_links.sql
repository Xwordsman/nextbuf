UPDATE site_settings AS site
SET link_settings = site.link_settings || jsonb_build_object(
    'tag', available.prefix,
    'node_index', 'nodes',
    'prefixes', site.link_settings->'prefixes' || jsonb_build_object(available.prefix, 'tag')
)
FROM (
    SELECT candidate.prefix
    FROM site_settings AS settings
    CROSS JOIN LATERAL generate_series(1, 1 + (SELECT count(*) FROM jsonb_object_keys(settings.link_settings->'prefixes'))) AS n(number)
    CROSS JOIN LATERAL (VALUES (CASE WHEN n.number = 1 THEN 'tag' ELSE 'tag' || n.number END)) AS candidate(prefix)
    WHERE settings.singleton AND NOT (settings.link_settings->'prefixes' ? candidate.prefix)
    ORDER BY n.number
    LIMIT 1
) AS available
WHERE site.singleton;

ALTER TABLE site_settings ALTER COLUMN link_settings SET DEFAULT
    '{"style":"directory","topic":"t","node":"go","user":"u","tag":"tag","node_index":"nodes","prefixes":{"t":"topic","go":"node","n":"node","u":"user","tag":"tag"}}';
