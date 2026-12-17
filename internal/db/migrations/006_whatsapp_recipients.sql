-- People who receive WhatsApp messages, each with their own choice of what to receive.
CREATE TABLE whatsapp_recipients (
    id       bigint GENERATED ALWAYS AS IDENTITY PRIMARY KEY,
    name     text NOT NULL,
    number   text NOT NULL,
    enabled  boolean NOT NULL DEFAULT true,
    critical boolean NOT NULL DEFAULT true,
    warning  boolean NOT NULL DEFAULT true,
    recovery boolean NOT NULL DEFAULT true,
    logins   boolean NOT NULL DEFAULT false
);
CREATE UNIQUE INDEX whatsapp_recipients_number_key ON whatsapp_recipients (regexp_replace(number, '\D', '', 'g'));
