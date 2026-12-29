// Photographs the controller that run.sh started. UI, UI_USER and UI_PASSWORD come from there.
const { chromium } = require('playwright');
const path = require('path');
const out = process.argv[2];
const { UI, UI_USER, UI_PASSWORD } = process.env;
(async () => {
  const browser = await chromium.launch();
  const context = await browser.newContext({ ignoreHTTPSErrors: true, viewport: { width: 1600, height: 900 }, deviceScaleFactor: 2 });
  const page = await context.newPage();
  const shot = name => page.screenshot({ path: path.join(out, `${name}.png`) });
  const open = async (where, seen) => {
    await page.goto(`${UI}/manage/default/${where}`);
    await page.getByText(seen, { exact: true }).last().waitFor({ timeout: 30000 });
    await page.waitForTimeout(4000); // device pictures and counters load after the text
  };
  await page.goto(`${UI}/manage/account/login`);
  await page.fill('input[name=username]', UI_USER);
  await page.fill('input[name=password]', UI_PASSWORD);
  await page.keyboard.press('Enter');
  await page.waitForURL('**/manage/default/**', { timeout: 30000 });
  await page.getByText('Remind Me Later').click({ timeout: 20000 }).catch(() => {}); // advert for UniFi OS Server
  await open('devices', 'EAV XG 24 PoE');
  await shot('devices');
  await page.getByText('EAV XG 24 PoE', { exact: true }).last().click();
  await page.getByText('Port Manager').first().waitFor();
  await page.waitForTimeout(3000);
  await shot('switch-ports');
  await open('devices', 'E7');
  await page.getByText('E7', { exact: true }).last().click();
  await page.getByText('AirView').first().waitFor();
  await page.waitForTimeout(3000);
  await shot('access-point');
  await page.setViewportSize({ width: 2000, height: 1000 }); // wide enough for every client
  await open('topology', 'Selection Spotlight'); // the map itself is a canvas
  await shot('topology');
  await browser.close();
})().catch(e => { console.error(e.message); process.exit(1); });
