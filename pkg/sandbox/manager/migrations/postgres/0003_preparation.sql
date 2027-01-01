-- Preparation items: one column on sandboxes.
--
-- preparation holds Declaration.Preparation as JSON text, like mounts and
-- ports; '{}' is a declaration without items. Rows written before this
-- migration take that default.
ALTER TABLE sandboxes ADD COLUMN IF NOT EXISTS preparation TEXT NOT NULL DEFAULT '{}';
