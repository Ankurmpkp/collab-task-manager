import { bootstrapApplication } from '@angular/platform-browser';
import { App } from './app/app';
import { appConfig } from './app/app.config';
import { Auth, AUTH } from './app/auth';

// Log in before the app starts, so every component can assume a signed-in user.
Auth.init()
  .then((auth) =>
    bootstrapApplication(App, { ...appConfig, providers: [...appConfig.providers, { provide: AUTH, useValue: auth }] }),
  )
  .catch((err) => {
    console.error(err);
    document.body.innerHTML = '<p style="font-family:sans-serif;padding:2rem">Could not reach the login server.</p>';
  });
