
# Product Requirement Document (PRD): Project SOLA

> **Historical record (naming note, 2026-12-04).** The original PRD (v1), mirrored from `Project SOLA Draft.docx` under the code name **Sola**. The product is now **owletly** ([ADR-0023](../adr/0023-rebrand-to-owletly.md)); this mirror keeps the original wording and is superseded by [PRD v2](prd-v2.md).

## 1. Executive Summary & Vision
Project SOLA is a modular Enterprise Resource Planning (ERP) and Conversational Commerce platform designed to unify enterprise operations with AI-driven social commerce. While providing core ERP capabilities (finance, inventory, order processing, and accounting), SOLA integrates a specialized F-Commerce AI Sales Agent, an automated fraud-verification engine tailored for high-friction social commerce markets like Bangladesh.
The target objective is to deliver an end-to-end quote-to-cash workflow across Meta social channels (Facebook Messenger, Instagram DMs) and Meta's official WhatsApp Business API, while actively mitigating Cash-on-Delivery (COD) fraud loss through predictive courier historical analytics and automated voice call confirmation.

## 2. Target Audience & User Personas
- Enterprise Administrator / Operations Manager: Manages overall business accounting, multi-location inventory, system roles, and financial reporting across retail and online sales channels.
- F-Commerce & Social Merchant: Operates medium-to-large social media commerce storefronts (clothing, cosmetics, gadgets, jewelry) requiring automated customer engagement, order taking, and logistics booking.
- Facebook Live Broadcaster: Runs real-time video sales events and needs automated comment parsing, stock-lock reservations, and instant private checkout link generation.
- End-Consumer: Social media shopper who interacts via text, voice notes, or interactive landing pages to browse products, use WebAR try-on, and confirm COD orders.

## 3. Scope-Bounded Feature Specifications

### Module A: Core ERP Foundations
- Multi-Company & Multi-Currency Financial Ledger: Double-entry accounting system with automatic tax localization (e.g., VAT), automated bank reconciliation, and customizable account charts.
- Inventory & Warehouse Management: Real-time multi-warehouse stock tracking, lot/serial number management, barcode scanning support, and automated reorder threshold triggers.
- Order & Invoicing Engine: Automated quote-to-invoice pipeline supporting standard commercial invoicing, return management, and credit notes.

### Module B: F-Commerce AI Sales Agent (Feature Integration)
- Omnichannel Conversational Commerce: 24/7 NLP chat engagement across Facebook Messenger, Instagram DMs, and Meta Official WhatsApp Business API, handling customer queries in Bengali, English, and mixed Banglish.
- Multimodal Input Processing: Capability to interpret text queries, customer-submitted product photo matches against catalog records, and native Bengali voice note inputs.
- Seasonal Catalog & Dynamic Pricing Rules:
  - Seasonal Tags: Sellers set active operational months per SKU (e.g., thermal wear active November–February).
  - Dual Pricing Mechanics: Manual specification of in-season vs. off-season pricing; AI automatically quotes based on system date.
  - Event Seasons: Custom short-duration pricing overlays for festivals (Eid, Puja, Pohela Boishakh, Ramadan, Monsoon).
  - Off-Season Logic: Configurable behavior per product: hide item, display off-season price, or enable pre-order bookings.
  - Automated Restock & Season Alerts: System triggers alerts to merchants prior to season start and fires outbound re-engagement broadcasts to historic buyers.
- Mobile-Optimized Order Landing Page: Lightweight web page embedded in chat for rapid single-page checkout, reducing multi-turn back-and-forth chat friction.
- Facebook Live Commerce Engine: Stream comment parser that monitors designated product purchase codes during live video sessions, sends automated private order links, locks inventory temporarily, and completes checkouts.

### Module C: Predictive Fraud Protection & Logistics Gatekeeper (PDF Feature Integration)
- Courier History Telemetry & Fraud Scoring: Aggregates delivery and return historical metrics from courier APIs (e.g., Steadfast, Pathao) and internal cross-merchant reputation ledgers to generate a customer risk score () based on phone number history.
- Autonomous Bengali AI Voice Confirmation Call: Pre-dispatch automated outbound telephony call using conversational Bengali voice synthesis to verify shipping address and explicit order commitment before courier assignment.
- Risk-Adaptive Advance Delivery Fee Gateway: Automatically routes high-risk COD orders () to mandate upfront delivery charge payments via mobile financial services (bKash/Nagad) before courier booking approval.

### Module D: Marketing Intelligence & Financial Attribution (PDF Feature Integration)
- Boosted Post & Ad Attribution: Direct integration with Meta Ad API to link boosted social posts and ad campaigns to specific chat sessions, conversion events, and completed orders.
- Net Realized Profit Dashboard: Real-time analytics displaying net profit calculated after deducting Cost of Goods Sold (COGS), Meta ad spend, multi-way courier shipping fees, and refused COD return losses.

### Module E: Interactive XR & Gamification Extensions (PDF Feature Integration)
- WebAR Virtual Try-On: Native browser-based AR links sent via chat allowing shoppers to visualize eyewear, cosmetics, jewelry, watches, and apparel.
- In-Chat Gamification Engine: Interactive mini-games (Spin-the-Wheel, Scratch Cards) within messaging channels to distribute discount vouchers and drive repeat sales.
- 3D Interactive Product Display: Embedded 360-degree interactive 3D model viewers on product pages.

## 4. Scope Boundaries & Phasing

[IMAGE]


### Out-of-Scope (Explicit Exclusions)
- First-party delivery logistics or physical shipping operations.
- Independent merchant website/Shopify-style storefront builder.
- Targeting geographic markets outside Bangladesh during Phases 1–4.
- Languages other than Bengali and English for voice and NLP operations.

# 

# System Architecture

## 1. Architectural Topology
Project X Mark 2 utilizes an event-driven modular architecture. The core application logic is implemented in Go for low-latency concurrency, paired with Python for dedicated ML/NLP and voice execution tasks.

[IMAGE]


## 2. Component Breakdown

### A. API Gateway & Ingress Layer
- Protocols: HTTPS, WebSockets (for Live Commerce streaming and chat).
- Functions: JWT/OAuth authentication, TLS termination, IP rate limiting, and webhook validation for Meta Graph and WhatsApp API endpoints.

### B. Messaging Gateway & Webhook Ingestion Engine
- Meta Messenger & Instagram Worker: Receives webhooks, validates payloads, parses text, images, and attachments, and dispatches message events to the Event Bus.
- Official WhatsApp Business API Handler: Manages official Meta Cloud API sessions to ensure compliant messaging and eliminate account suspension risks associated with non-official QR-linking methods.

### C. Conversational AI & NLP Pipeline
- Language Models: Fine-tuned small language models (SLM) for Bengali, Banglish, and English text understanding.
- RAG Catalog Engine: Vector Database storing SKU embeddings for image and text similarity search against product catalogs.
- Voice Processor: Bengali Speech-to-Text (STT) pipeline for processing customer voice notes.

### D. Fraud Detection & Telephony Engine
- Courier Telemetry Connector: Async worker fetching delivery success/refusal history from Steadfast, Pathao, and internal shared merchant ledgers.
- Bangla Voice Call Orchestrator: Outbound SIP/PSTN telephony gateway connected to a Bengali TTS engine to execute automated order confirmation calls.

## 

## 

## 

## 

## 

## 

## 

## 

## 

## 

## 

## 3. Integration Data Flow Architecture

### Sequence Flow: Chat-to-Order with Fraud Gatekeeper

[IMAGE]


# 

# 

# 

# 

# 

# 

# 

# System Design Notes

## 1. Database Schema & Data Models

### PostgreSQL Core Schemas



SQL
-- Enable PostGIS or Vector extensions if needed
CREATE EXTENSION IF NOT EXISTS "uuid-ossp";

-- Merchants Table
CREATE TABLE merchants (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    business_name VARCHAR(255) NOT NULL,
    phone_number VARCHAR(20) UNIQUE NOT NULL,
    created_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP
);

-- Products Table with Seasonal Support
CREATE TABLE products (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    merchant_id UUID REFERENCES merchants(id) ON DELETE CASCADE,
    sku VARCHAR(100) NOT NULL,
    name VARCHAR(255) NOT NULL,
    base_price NUMERIC(10, 2) NOT NULL,
    off_season_price NUMERIC(10, 2),
    is_seasonal BOOLEAN DEFAULT FALSE,
    active_start_month INT CHECK (active_start_month BETWEEN 1 AND 12),
    active_end_month INT CHECK (active_end_month BETWEEN 1 AND 12),
    off_season_behavior VARCHAR(20) CHECK (off_season_behavior IN ('hide', 'show_off_price', 'pre_order')),
    created_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP,
    UNIQUE(merchant_id, sku)
);

-- Seasonal Event Overrides
CREATE TABLE product_event_pricing (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    product_id UUID REFERENCES products(id) ON DELETE CASCADE,
    event_name VARCHAR(100) NOT NULL, -- e.g., 'Eid', 'Puja', 'Monsoon'
    event_price NUMERIC(10, 2) NOT NULL,
    start_date DATE NOT NULL,
    end_date DATE NOT NULL
);

-- Customer Table
CREATE TABLE customers (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    phone_number VARCHAR(20) UNIQUE NOT NULL,
    full_name VARCHAR(255),
    delivery_address TEXT,
    created_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP
);

-- Fraud Scores & Courier Telemetry Cache
CREATE TABLE customer_fraud_telemetry (
    phone_number VARCHAR(20) PRIMARY KEY,
    total_orders INT DEFAULT 0,
    successful_deliveries INT DEFAULT 0,
    refused_deliveries INT DEFAULT 0,
    risk_score NUMERIC(5, 2) DEFAULT 0.00,
    last_updated TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP
);

-- Orders Table
CREATE TABLE orders (
    id UUID PRIMARY KEY DEFAULT uuid_generate_v4(),
    merchant_id UUID REFERENCES merchants(id),
    customer_id UUID REFERENCES customers(id),
    channel VARCHAR(50) CHECK (channel IN ('messenger', 'instagram', 'whatsapp', 'live_stream')),
    total_amount NUMERIC(10, 2) NOT NULL,
    advance_fee_amount NUMERIC(10, 2) DEFAULT 0.00,
    advance_fee_paid BOOLEAN DEFAULT FALSE,
    fraud_risk_score NUMERIC(5, 2),
    status VARCHAR(50) CHECK (status IN ('pending_verification', 'voice_confirming', 'advance_required', 'ready_for_dispatch', 'dispatched', 'refused', 'delivered')),
    courier_tracking_id VARCHAR(100),
    created_at TIMESTAMP WITH TIME ZONE DEFAULT CURRENT_TIMESTAMP
);


## 

## 

## 2. Fraud Detection Scoring Algorithm Design

### Mathematical Formulation
The Fraud Score  represents the calculated probability of Cash-on-Delivery (COD) refusal or return.




Where:
- : Number of successfully completed deliveries across couriers.
- : Total parcels booked for this phone number.
- : Smoothing factor () to handle cold-start cases.
- : Absolute count of refused/returned parcels.
- : Binary indicator ( if flagged on merchant shared blacklist, else ).
- Weights: , , .

### Risk Threshold Execution Rules
- Low Risk (): Automated dispatch approval. Order passed directly to courier API booking.
- Medium Risk (): Trigger Outbound Bengali AI Voice Confirmation Call.
- High Risk (): Mandate Upfront Mobile Wallet (bKash/Nagad) Delivery Charge Payment before order processing.

## 3. Performance, Privacy, & Security Engineering

### A. Privacy-Preserving Reputation Ledger
To comply with customer privacy and avoid exposing Personal Identifiable Information (PII), phone numbers are hashed using SHA-256 with a salt prior to cross-merchant aggregation. Scores reflect historical delivery metrics without exposing customer names, specific purchases, or underlying merchant identities.

### B. Low-Latency Infrastructure & Caching
- Response Caching: Frequently asked catalog questions, seasonal price quotes, and store policy queries are cached in Redis to achieve sub-100ms response times and minimize LLM inference costs.
- Async Processing: All heavy analytical processes (ad attribution calculations, voice call generation, courier historical queries) are processed asynchronously via task queues (Asynq/Redis) to prevent blocking incoming chat webhooks.

### C. System Isolation & Confinement
- Container Security: Deploy services using systemd sandboxing and AppArmor profiles to restrict container access to storage and network interfaces.
- Meta & API Key Management: Credentials for Meta Cloud API and WhatsApp integration are stored in encrypted vaults and accessed via scoped environment tokens to prevent account hijack risks.