import json
import os
import re
import subprocess
from pathlib import Path

env_text = Path('/opt/newapi/.env').read_text()
dsn = re.search(r'^SQL_DSN=(.*)$', env_text, re.M).group(1).strip()
creds, rest = dsn.split('@tcp(', 1)
user, password = creds.split(':', 1)
host_port, dbpart = rest.split(')/', 1)
db = dbpart.split('?', 1)[0]
mysql = '/www/server/mysql/bin/mysql'
env = os.environ.copy()
env['MYSQL_PWD'] = password
base = [mysql, '--batch', '--raw', '-N', '-h' + host_port.split(':')[0], '-u' + user, db]
keys = ['ModelRatio', 'CompletionRatio', 'CacheRatio', 'CreateCacheRatio', 'ModelBillingMode', 'ModelBillingExpr']
key_sql = ','.join("'" + k + "'" for k in keys)
query = "SELECT `key`,value FROM options WHERE `key` IN (" + key_sql + ")"
result = subprocess.run(base + ['-e', query], env=env, text=True, capture_output=True, check=True)
maps = {}
for line in result.stdout.splitlines():
    key, value = line.split('\t', 1)
    maps[key] = json.loads(value)

models = {
    'fable-5': (26.25, 5.0, 0.10, 1.25),
    'fable-5-1': (26.25, 5.0, 0.025, 1.25),
    'opus-4-5-20251101': (13.125, 5.0, 0.10, 1.25),
    'opus-4-6': (13.125, 5.0, 0.10, 1.25),
    'opus-4-7': (13.125, 5.0, 0.10, 1.25),
    'opus-4-8': (13.125, 5.0, 0.10, 1.25),
    'opus-5': (13.125, 5.0, 0.10, 1.25),
    'opus-5-5': (10.5, 5.0, 0.05, 1.25),
    'sonnet-4-6': (7.875, 5.0, 0.10, 1.25),
    'sonnet-5': (5.25, 5.0, 0.10, 1.25),
}
for suffix, (model_ratio, completion_ratio, cache_ratio, create_cache_ratio) in models.items():
    name = '[官A]claude-' + suffix
    maps.setdefault('ModelRatio', {})[name] = model_ratio
    maps.setdefault('CompletionRatio', {})[name] = completion_ratio
    maps.setdefault('CacheRatio', {})[name] = cache_ratio
    maps.setdefault('CreateCacheRatio', {})[name] = create_cache_ratio

dynamic = '[官A]claude-sonnet-5-5'
maps.setdefault('ModelBillingMode', {})[dynamic] = 'tiered_expr'
maps.setdefault('ModelBillingExpr', {})[dynamic] = 'tier("base", p * 10.5 + c * 52.5 + cr * 1.05 + cc * 13.125 + cc1h * 21)'

for key, value in maps.items():
    value_json = json.dumps(value, ensure_ascii=False, separators=(',', ':'))
    escaped_value = value_json.replace('\\', '\\\\').replace("'", "\\'")
    escaped_key = key.replace('\\', '\\\\').replace("'", "\\'")
    sql = "INSERT INTO options (`key`,value) VALUES ('%s','%s') ON DUPLICATE KEY UPDATE value=VALUES(value)" % (escaped_key, escaped_value)
    subprocess.run(base + ['-e', sql], env=env, check=True)

print('updated:', ','.join(models.keys()))
print('dynamic:', dynamic)
print('expr:', maps['ModelBillingExpr'][dynamic])
