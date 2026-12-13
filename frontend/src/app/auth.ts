import { InjectionToken } from '@angular/core';
import Keycloak from 'keycloak-js';
import { config } from './config';

/**
 * Login with Keycloak: OpenID Connect authorization code flow with PKCE. The app never sees a
 * password; it holds a short-lived access token and refreshes it before each use.
 */
export class Auth {
  constructor(private readonly kc: Keycloak) {}

  static async init(): Promise<Auth> {
    const kc = new Keycloak({ url: config.keycloakUrl, realm: config.realm, clientId: config.clientId });
    await kc.init({ onLoad: 'login-required', pkceMethod: 'S256', checkLoginIframe: false });
    return new Auth(kc);
  }

  /** A token valid for at least 30 more seconds. */
  async token(): Promise<string> {
    await this.kc.updateToken(30);
    return this.kc.token!;
  }

  get username(): string {
    return (this.kc.tokenParsed?.['preferred_username'] as string) ?? '';
  }

  logout(): void {
    this.kc.logout({ redirectUri: location.origin });
  }
}

export const AUTH = new InjectionToken<Auth>('AUTH');
