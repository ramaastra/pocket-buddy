import { NextRequest, NextResponse } from 'next/server';
import { frontendResponseHeaders } from './app/security-headers';

export function middleware(request: NextRequest) {
  const response = NextResponse.next();
  // Keep HTML out of intermediary caches while retaining framework caching for static assets.
  for (const [name, value] of Object.entries(frontendResponseHeaders(request.nextUrl.pathname, request.nextUrl.protocol))) {
    response.headers.set(name, value);
  }
  return response;
}

export const config = { matcher: '/:path*' };
