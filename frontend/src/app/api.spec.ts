import { HttpClient, HttpErrorResponse, provideHttpClient, withInterceptors } from '@angular/common/http';
import { HttpTestingController, provideHttpClientTesting } from '@angular/common/http/testing';
import { TestBed } from '@angular/core/testing';
import { authInterceptor, conflictOf } from './api';
import { AUTH } from './auth';

describe('authInterceptor', () => {
  let http: HttpClient;
  let ctl: HttpTestingController;

  beforeEach(() => {
    TestBed.configureTestingModule({
      providers: [
        provideHttpClient(withInterceptors([authInterceptor])),
        provideHttpClientTesting(),
        { provide: AUTH, useValue: { token: async () => 'abc' } },
      ],
    });
    http = TestBed.inject(HttpClient);
    ctl = TestBed.inject(HttpTestingController);
  });

  it('adds the bearer token to API calls', async () => {
    http.get('/api/me').subscribe();
    await Promise.resolve();
    const req = ctl.expectOne('/api/me');
    expect(req.request.headers.get('Authorization')).toBe('Bearer abc');
    req.flush({});
  });

  it('leaves other requests alone', () => {
    http.get('/assets/x.json').subscribe();
    const req = ctl.expectOne('/assets/x.json');
    expect(req.request.headers.has('Authorization')).toBe(false);
    req.flush({});
  });
});

describe('conflictOf', () => {
  it('returns the current task from a 409', () => {
    const err = new HttpErrorResponse({ status: 409, error: { current: { id: 1, version: 4 } } });
    expect(conflictOf(err)).toEqual({ id: 1, version: 4 });
  });

  it('returns null for other errors', () => {
    expect(conflictOf(new HttpErrorResponse({ status: 500 }))).toBeNull();
    expect(conflictOf(new Error('x'))).toBeNull();
  });
});
