-- Currently listed jobs per crawling seed/source on the admin Sources page.
-- `opportunities.source_id` is the seeded source's id; hidden=false and
-- status='active' are the same filters the public job listing uses.
SELECT
  s.id,
  COALESCE(NULLIF(s.name, ''), s.base_url, s.id) AS seed,
  s.base_url,
  s.type,
  s.status,
  s.country,
  count(o.canonical_id) AS listed_jobs
FROM sources s
LEFT JOIN opportunities o
  ON o.source_id = s.id
 AND o.hidden = false
 AND o.status = 'active'
GROUP BY s.id, s.name, s.base_url, s.type, s.status, s.country
ORDER BY listed_jobs DESC, seed;

-- Single named seed, e.g. UgandaJobsonline:
-- SELECT * FROM (
--   <query above>
-- ) t WHERE seed ILIKE '%uganda%' OR base_url ILIKE '%uganda%';
