CREATE TABLE monitor_alert_service_group (
    `service_id` BIGINT NOT NULL,
    `group_id` VARCHAR(36) NOT NULL,
    PRIMARY KEY (service_id, group_id),
    CONSTRAINT monitor_alert_service_group_service_fk FOREIGN KEY (service_id) REFERENCES assets_application_service(id) ON DELETE CASCADE
);
