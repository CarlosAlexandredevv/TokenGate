ALTER TABLE api_keys
    ADD COLUMN IF NOT EXISTS rpm_limit INTEGER CHECK (rpm_limit IS NULL OR rpm_limit > 0),
    ADD COLUMN IF NOT EXISTS tpm_limit INTEGER CHECK (tpm_limit IS NULL OR tpm_limit > 0);
