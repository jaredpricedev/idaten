-- The app was called Muster until now. Two switches inside the database and the app's own bots carried that name.
-- Both spellings of the switches work, so that pods of the previous version can go on during the upgrade.
CREATE OR REPLACE FUNCTION audit_guard() RETURNS trigger LANGUAGE plpgsql AS $$
BEGIN
  IF TG_OP = 'DELETE' AND 'on' IN (current_setting('idaten.audit_retention', true), current_setting('muster.audit_retention', true))
     AND OLD.at < now() - interval '89 days' THEN
    RETURN OLD;
  END IF;
  RAISE EXCEPTION 'audit_log is append-only';
END $$;

DROP TRIGGER message_reacted ON reactions;
CREATE CONSTRAINT TRIGGER message_reacted AFTER INSERT OR DELETE ON reactions DEFERRABLE INITIALLY DEFERRED FOR EACH ROW
  WHEN (current_setting('idaten.importing', true) IS DISTINCT FROM 'on' AND current_setting('muster.importing', true) IS DISTINCT FROM 'on')
  EXECUTE FUNCTION message_reacted();

-- The same accounts under the new name, so that what they posted stays theirs. A person who has the name keeps it.
UPDATE users SET username = 'idaten', email = 'idaten@bots.invalid', display_name = 'Idaten'
  WHERE username = 'muster' AND kind = 'bot' AND owner_id IS NULL AND auth_source = 'bot'
    AND NOT EXISTS (SELECT 1 FROM users WHERE username = 'idaten' OR email = 'idaten@bots.invalid');
UPDATE users SET username = 'idaten-playbooks', email = 'idaten-playbooks@idaten.invalid'
  WHERE username = 'muster-playbooks' AND kind = 'bot' AND auth_source = 'bot'
    AND NOT EXISTS (SELECT 1 FROM users WHERE username = 'idaten-playbooks' OR email = 'idaten-playbooks@idaten.invalid');
