// Запуск: node --test relay/worker.test.mjs
import test from 'node:test';
import assert from 'node:assert/strict';
import worker from './worker.js';
import { gzipSync } from 'node:zlib';

function kv() {
  const m = new Map();
  return { m, get: async k => (m.has(k) ? m.get(k) : null), put: async (k, v) => { m.set(k, v); } };
}
const mkEnv = () => ({ KV: kv(), BOT_TOKEN: '111:SECRETTOKEN', REPORT_CHAT: '-100500', HOOK_SECRET: 'hooksecret_hooksecret_hooksecret' });
const secret = 'a'.repeat(48);

let sentToTg = [];
globalThis.fetch = async (u, init) => {
  sentToTg.push({ u, init });
  if (u.endsWith('/sendDocument')) return new Response(JSON.stringify({ ok: true, result: { message_id: 777 } }));
  if (u.endsWith('/setWebhook')) return new Response(JSON.stringify({ ok: true }));
  return new Response('{}');
};

async function sendReport(env, sec = secret, ip = '1.1.1.1') {
  const f = new FormData();
  f.append('secret', sec); f.append('version', '1.4.42'); f.append('os', 'Windows');
  f.append('file', new File(['журнал'], 'r.txt'));
  return worker.fetch(new Request('https://w.dev/report', { method: 'POST', body: f, headers: { 'cf-connecting-ip': ip } }), env);
}
const hook = (env, msg, sec = env.HOOK_SECRET) =>
  worker.fetch(new Request('https://w.dev/hook', { method: 'POST', body: JSON.stringify({ message: msg }), headers: { 'x-telegram-bot-api-secret-token': sec } }), env);
const replies = (env, items) =>
  worker.fetch(new Request('https://w.dev/replies', { method: 'POST', body: JSON.stringify({ items }) }), env).then(r => r.json());

test('полный путь: отчёт → ответ автора → программа получает', async () => {
  const env = mkEnv(); sentToTg = [];
  const r = await (await sendReport(env)).json();
  assert.equal(r.ok, true); assert.match(r.no, /^\d{5}$/);
  assert.ok(sentToTg[0].u.includes('/bot111:SECRETTOKEN/sendDocument'));
  assert.equal(sentToTg[0].init.body.get('chat_id'), '-100500');
  assert.ok(sentToTg[0].init.body.get('caption').includes('Отчёт №' + r.no));

  assert.equal((await hook(env, { message_id: 900, date: 5, chat: { id: -100500 }, text: 'Выйди и войди заново', reply_to_message: { message_id: 777 } })).status, 200);
  const got = await replies(env, [{ no: r.no, secret, after: 0 }]);
  assert.equal(got.replies.length, 1);
  assert.equal(got.replies[0].text, 'Выйди и войди заново');
  assert.equal(got.replies[0].id, 900);
  // после «after» ничего нового
  assert.equal((await replies(env, [{ no: r.no, secret, after: 900 }])).replies.length, 0);
  // второй ответ, и ответ на ответ
  await hook(env, { message_id: 901, chat: { id: -100500 }, text: 'И ещё', reply_to_message: { message_id: 900 } });
  assert.equal((await replies(env, [{ no: r.no, secret, after: 900 }])).replies[0].text, 'И ещё');
});

test('чужой секрет и чужой номер ничего не получают', async () => {
  const env = mkEnv();
  const r = await (await sendReport(env)).json();
  await hook(env, { message_id: 900, chat: { id: -100500 }, text: 'личное', reply_to_message: { message_id: 777 } });
  assert.equal((await replies(env, [{ no: r.no, secret: 'b'.repeat(48), after: 0 }])).replies.length, 0);
  assert.equal((await replies(env, [{ no: '12345', secret, after: 0 }])).replies.length, 0);
  assert.equal((await replies(env, [{ no: 'abc', secret: 'zz', after: 0 }])).replies.length, 0);
});

test('вебхук без секрета и сообщения из других групп игнорируются', async () => {
  const env = mkEnv();
  const r = await (await sendReport(env)).json();
  assert.equal((await hook(env, {}, 'wrong')).status, 403);
  await hook(env, { message_id: 901, chat: { id: -999 }, text: 'чужая группа', reply_to_message: { message_id: 777 } });
  await hook(env, { message_id: 902, chat: { id: -100500 }, text: 'не ответ на отчёт', reply_to_message: { message_id: 5 } });
  await hook(env, { message_id: 903, chat: { id: -100500 }, text: 'не reply' });
  assert.equal((await replies(env, [{ no: r.no, secret, after: 0 }])).replies.length, 0);
});

test('лимит отчётов с одного адреса и плохой запрос', async () => {
  const env = mkEnv();
  for (let i = 0; i < 6; i++) assert.equal((await sendReport(env, secret, '2.2.2.2')).status, 200);
  assert.equal((await sendReport(env, secret, '2.2.2.2')).status, 429);
  assert.equal((await sendReport(env, secret, '3.3.3.3')).status, 200);
  assert.equal((await sendReport(env, 'короткий', '4.4.4.4')).status, 400);
});

test('/setup подключает вебхук только по ключу', async () => {
  const env = mkEnv(); sentToTg = [];
  assert.equal((await worker.fetch(new Request('https://w.dev/setup?key=bad'), env)).status, 403);
  const ok = await worker.fetch(new Request('https://w.dev/setup?key=' + env.HOOK_SECRET), env);
  assert.equal(ok.status, 200);
  const sent = JSON.parse(sentToTg[0].init.body);
  assert.equal(sent.url, 'https://w.dev/hook'); assert.equal(sent.secret_token, env.HOOK_SECRET);
});

test('сжатый отчёт распаковывается и уходит в Telegram обычным текстом', async () => {
  const env = mkEnv(); sentToTg = [];
  const f = new FormData();
  f.append('secret', secret); f.append('gz', '1');
  f.append('file', new File([gzipSync(Buffer.from('сжатый журнал'))], 'r.txt.gz'));
  const r = await (await worker.fetch(new Request('https://w.dev/report', { method: 'POST', body: f, headers: { 'cf-connecting-ip': '9.9.9.9' } }), env)).json();
  assert.equal(r.ok, true);
  assert.equal(await sentToTg[0].init.body.get('document').text(), 'сжатый журнал');
});

test('«бомба» и битый архив отклоняются', async () => {
  const env = mkEnv();
  for (const [data, ip] of [[gzipSync(Buffer.alloc(5 * 1024 * 1024)), '8.8.8.1'], [Buffer.from('не архив'), '8.8.8.2']]) {
    const f = new FormData();
    f.append('secret', secret); f.append('gz', '1'); f.append('file', new File([data], 'r.gz'));
    const res = await worker.fetch(new Request('https://w.dev/report', { method: 'POST', body: f, headers: { 'cf-connecting-ip': ip } }), env);
    assert.equal(res.status, 400);
  }
});
