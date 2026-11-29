-- opportunity_identities allowed one hard key per canonical (a unique index
-- on canonical_id). Cross-source dedupe maps several boards' hard keys to one
-- canonical; the model now declares a plain index under another name, and
-- gorm never drops an index a model stopped declaring. Idempotent.
DROP INDEX IF EXISTS idx_opportunity_identities_canonical_id;
