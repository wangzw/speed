-- Preparation items: one column on sandboxes.
--
-- preparation holds Declaration.Preparation as JSON text, like mounts and
-- ports; '{}' is a declaration without items. Rows written before this
-- migration take that default. SQLite has no ADD COLUMN IF NOT EXISTS; a
-- migration is applied once and recorded.
ALTER TABLE sandboxes ADD COLUMN preparation TEXT NOT NULL DEFAULT '{}';
