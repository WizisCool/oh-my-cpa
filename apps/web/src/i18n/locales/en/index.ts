import type { Catalog } from '../../catalog';
import shell from './shell';
import agent from './agent';
import dashboard from './dashboard';
import insights from './insights';
import trends from './trends';
import ranking from './ranking';
import logs from './logs';
import usageEvents from './usageEvents';
import apiConnections from './apiConnections';
import authFiles from './authFiles';
import oauth from './oauth';
import quota from './quota';
import config from './config';
import resources from './resources';
import models from './models';
import pricing from './pricing';
import plugins from './plugins';
import system from './system';
import settings from './settings';
import routing from './routing';

export default {
  ...shell,
  ...agent,
  ...dashboard,
  ...insights,
  ...trends,
  ...ranking,
  ...logs,
  ...usageEvents,
  ...apiConnections,
  ...authFiles,
  ...oauth,
  ...quota,
  ...config,
  ...resources,
  ...models,
  ...pricing,
  ...plugins,
  ...system,
  ...settings,
  ...routing,
} satisfies Catalog;
