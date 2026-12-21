// Explicit visual fixture: the overview right after sampling begins, with two
// recorded seconds inside the fixed 72-sample window.
import { mount } from 'nsh';
import { DesktopApp } from '../src/desktop/app';
import { usePreviewTransport } from '../src/desktop/client';
import { desktopFixtureTransport } from '../src/desktop/fixture';
const dispatch = desktopFixtureTransport();
const history = [{ down: 5529, up: 25395 }, { down: 4608, up: 24576 }];
usePreviewTransport(async (method, params) => {
  const result = JSON.parse(JSON.stringify(await dispatch(method, params)));
  if (method === 'desktop.snapshot') {
    result.history = history;
    result.status.traffic = { ...result.status.traffic, ...history[history.length - 1] };
  }
  return result;
});
mount(DesktopApp);
