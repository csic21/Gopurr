// Explicit visual fixture: seven recorded seconds with an isolated spike,
// matching the first seconds of a live overview session.
import { mount } from 'nsh';
import { DesktopApp } from '../src/desktop/app';
import { usePreviewTransport } from '../src/desktop/client';
import { desktopFixtureTransport } from '../src/desktop/fixture';
const dispatch = desktopFixtureTransport();
const history = [
  { down: 13100, up: 13900 },
  { down: 14800, up: 14500 },
  { down: 9200, up: 15100 },
  { down: 85400, up: 14700 },
  { down: 9800, up: 13900 },
  { down: 12600, up: 14200 },
  { down: 14540, up: 15052 },
];
usePreviewTransport(async (method, params) => {
  const result = JSON.parse(JSON.stringify(await dispatch(method, params)));
  if (method === 'desktop.snapshot') {
    result.history = history;
    result.status.traffic = { ...result.status.traffic, ...history[history.length - 1] };
  }
  return result;
});
mount(DesktopApp);
