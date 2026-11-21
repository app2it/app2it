-- Sign-in can match a user by the externalId their identity provider sent
-- over SCIM (Okta sends its user ID, which is also the OIDC subject; D100).
CREATE INDEX scim_profiles_external_id_idx ON scim_profiles (external_id) WHERE external_id <> '';
