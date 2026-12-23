export function frontendResponseHeaders(pathname: string, protocol: string): Record<string, string> {
  const isStaticAsset = pathname.startsWith('/_next/static/') || pathname === '/_next/image' || pathname.startsWith('/_next/image/') || /\.(?:avif|css|eot|gif|ico|jpe?g|js|map|png|svg|webp|woff2?)$/i.test(pathname);
  return {
    ...(isStaticAsset ? {} : { 'Cache-Control': 'private, no-store' }),
    ...(protocol === 'https:' ? { 'Strict-Transport-Security': 'max-age=31536000; includeSubDomains' } : {}),
  };
}
