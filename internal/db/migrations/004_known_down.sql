-- Endpoints taken down on purpose: still checked, but they raise no alerts.
ALTER TABLE endpoint_monitors ADD COLUMN known_down boolean NOT NULL DEFAULT false;
