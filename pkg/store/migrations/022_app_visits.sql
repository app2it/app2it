-- People who used a protected app, per UTC day (usage analytics, D91).
CREATE TABLE app_visits (
    project_id TEXT NOT NULL REFERENCES projects (id) ON DELETE CASCADE,
    day        DATE NOT NULL,
    user_id    TEXT NOT NULL REFERENCES users (id) ON DELETE CASCADE,
    PRIMARY KEY (project_id, day, user_id)
);
CREATE INDEX app_visits_day_idx ON app_visits (day);
