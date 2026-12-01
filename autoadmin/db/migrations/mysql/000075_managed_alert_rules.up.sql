CREATE TABLE `monitor_managed_alert_draft` (
  `id` bigint NOT NULL,
  `rules` json NOT NULL,
  PRIMARY KEY (`id`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
INSERT INTO monitor_managed_alert_draft (id, rules) VALUES (1, '[]');

CREATE TABLE `monitor_managed_alert_release` (
  `id` bigint NOT NULL AUTO_INCREMENT,
  `version` varchar(36) NOT NULL,
  `rules` json NOT NULL,
  `rules_yaml` longtext NOT NULL,
  PRIMARY KEY (`id`),
  UNIQUE KEY `monitor_managed_alert_release_version_uniq` (`version`)
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4;
