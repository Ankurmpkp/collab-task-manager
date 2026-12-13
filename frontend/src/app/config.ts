/** Where Keycloak lives. Matches deploy/keycloak/taskapp-realm.json and docker-compose.yml. */
export const config = {
  keycloakUrl: 'http://localhost:8180',
  realm: 'taskapp',
  clientId: 'taskapp-web',
};
