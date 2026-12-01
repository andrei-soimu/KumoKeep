import { mount } from 'svelte';
import App from './App.svelte';
import { app } from './lib/api';
import { setHome } from './lib/format';
import { isLocale, setLocale } from './paraglide/runtime.js';

// The language follows the system (LANGUAGE, LC_ALL…), like the tray menu.
const info = await app.info();
if (isLocale(info.language)) setLocale(info.language, { reload: false });
document.documentElement.lang = info.language;
setHome(info.home);

mount(App, { target: document.getElementById('app')!, props: { info } });
