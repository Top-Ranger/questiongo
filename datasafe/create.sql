CREATE DATABASE questiongo;
-- InnoDB is required so that each submission is stored atomically in a single transaction.
CREATE TABLE questiongo.data (id BIGINT UNSIGNED AUTO_INCREMENT, questionnaire VARCHAR(200) NOT NULL, question VARCHAR(200) NOT NULL, data LONGTEXT NOT NULL, PRIMARY KEY(id)) ENGINE=InnoDB;
CREATE INDEX qda ON questiongo.data (questionnaire,question);
-- Migration for existing installations (check with: SELECT ENGINE FROM information_schema.TABLES WHERE TABLE_SCHEMA='questiongo' AND TABLE_NAME='data';):
-- ALTER TABLE questiongo.data ENGINE=InnoDB;
