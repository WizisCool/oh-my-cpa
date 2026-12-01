-- The console no longer ships Sarasa Mono SC. A role that names the retired built-in
-- returns to the console's default, the platform's own stack. A reader who still wants
-- Sarasa chooses it from the fonts on their device, a choice their browser keeps.
UPDATE ui_preferences
SET pref_value = json_remove(pref_value, '$.ui')
WHERE pref_key = 'omc_fonts'
  AND json_valid(pref_value)
  AND json_extract(pref_value, '$.ui') = 'builtin:sarasa-mono';

UPDATE ui_preferences
SET pref_value = json_remove(pref_value, '$.mono')
WHERE pref_key = 'omc_fonts'
  AND json_valid(pref_value)
  AND json_extract(pref_value, '$.mono') = 'builtin:sarasa-mono';
