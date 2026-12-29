-- 单独安装在同一事务，沿用隔离站点的账号容量。上游密钥从不传入数据库。
SELECT init_pokoo_local(current_setting('relay.pokoo_catalog')::jsonb,
 (SELECT (value->>'limit')::int FROM jsonb_array_elements(current_setting('relay.lab_config')::jsonb->'stations')
     WHERE value->>'code'='POK-02'));
