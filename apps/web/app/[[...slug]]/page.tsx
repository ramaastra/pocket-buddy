import type { Metadata } from 'next';
import { getDocumentTitle, getPageTitle } from '../document-title';

type PageProps = { params: Promise<{ slug?: string[] }> };

export async function generateMetadata({ params }: PageProps): Promise<Metadata> {
  const { slug = [] } = await params;
  const path = slug.length ? `/${slug.join('/')}` : '/';
  return { title: getDocumentTitle(getPageTitle(path)) };
}

export default function Page() {
  return null;
}
