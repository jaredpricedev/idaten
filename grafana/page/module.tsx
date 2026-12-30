// Idaten as a Grafana app plugin of its own.
import React from 'react';
import { AppPlugin, PageLayoutType } from '@grafana/data';
import { PluginPage } from '@grafana/runtime';
import Chat from './Chat';

const Page = () => (
  <PluginPage layout={PageLayoutType.Custom}>
    <Chat />
  </PluginPage>
);
export const plugin = new AppPlugin<{}>().setRootPage(Page);
