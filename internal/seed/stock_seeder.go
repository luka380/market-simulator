package seed

import (
	"fmt"
	"math/rand"

	"github.com/market-simulator/internal/model"
	"github.com/market-simulator/internal/repository"
	"github.com/shopspring/decimal"
	"gorm.io/gorm"
)

type stockDef struct {
	Ticker string
	Name   string
	Sector string
}

var stockDefs = []stockDef{
	// Technology (~30)
	{Ticker: "APXT", Name: "Apex Technologies", Sector: "Technology"},
	{Ticker: "NVOX", Name: "NovaCore Semiconductors", Sector: "Technology"},
	{Ticker: "CYBN", Name: "CyberNet Systems", Sector: "Technology"},
	{Ticker: "QTUM", Name: "Quantum Computing Corp", Sector: "Technology"},
	{Ticker: "DGTL", Name: "Digital Dynamics", Sector: "Technology"},
	{Ticker: "NTWK", Name: "NetWork Solutions", Sector: "Technology"},
	{Ticker: "CLDR", Name: "CloudReach Platform", Sector: "Technology"},
	{Ticker: "SFTW", Name: "SoftWave Inc", Sector: "Technology"},
	{Ticker: "AIML", Name: "AI/ML Innovations", Sector: "Technology"},
	{Ticker: "RBTX", Name: "RoboTech Automation", Sector: "Technology"},
	{Ticker: "CHPX", Name: "ChipMax Design", Sector: "Technology"},
	{Ticker: "SEMX", Name: "SemiCore Electronics", Sector: "Technology"},
	{Ticker: "PLNR", Name: "PlanetaryAI", Sector: "Technology"},
	{Ticker: "ARXS", Name: "ArcticStream Data", Sector: "Technology"},
	{Ticker: "BYTA", Name: "ByteArray Software", Sector: "Technology"},
	{Ticker: "CDWV", Name: "CodeWave Tech", Sector: "Technology"},
	{Ticker: "ENCR", Name: "EncryptShield", Sector: "Technology"},
	{Ticker: "FBRX", Name: "FiberLink Networks", Sector: "Technology"},
	{Ticker: "GPUX", Name: "GPU Accelerate", Sector: "Technology"},
	{Ticker: "HALX", Name: "HaloTech VR", Sector: "Technology"},
	{Ticker: "IOTX", Name: "IoT Connect", Sector: "Technology"},
	{Ticker: "JVAX", Name: "JavaCore Systems", Sector: "Technology"},
	{Ticker: "KLNX", Name: "KleanCode Dev", Sector: "Technology"},
	{Ticker: "LNKD", Name: "LinkData Analytics", Sector: "Technology"},
	{Ticker: "MCRX", Name: "MicroRex Chips", Sector: "Technology"},
	{Ticker: "NRDX", Name: "NordTech Solutions", Sector: "Technology"},
	{Ticker: "OPSX", Name: "OpsMatrix", Sector: "Technology"},
	{Ticker: "PXLX", Name: "PixelForge Graphics", Sector: "Technology"},
	{Ticker: "QNTX", Name: "QuantumNet", Sector: "Technology"},
	{Ticker: "RSTR", Name: "ReStore Cloud", Sector: "Technology"},

	// Energy (~25)
	{Ticker: "PTRL", Name: "PetroLux Energy", Sector: "Energy"},
	{Ticker: "SOLR", Name: "SolarPeak Power", Sector: "Energy"},
	{Ticker: "WNDX", Name: "WindForce Renewables", Sector: "Energy"},
	{Ticker: "NGSX", Name: "NatGas Solutions", Sector: "Energy"},
	{Ticker: "HDRG", Name: "HydroGen Power", Sector: "Energy"},
	{Ticker: "URAN", Name: "UraniumX Mining", Sector: "Energy"},
	{Ticker: "COLE", Name: "CoalField Energy", Sector: "Energy"},
	{Ticker: "FRCK", Name: "FrackTech Drilling", Sector: "Energy"},
	{Ticker: "PPLN", Name: "PipeLine Corp", Sector: "Energy"},
	{Ticker: "RFNR", Name: "RefineryCo", Sector: "Energy"},
	{Ticker: "BTRX", Name: "BatteryMax Storage", Sector: "Energy"},
	{Ticker: "ETHN", Name: "Ethanol Green", Sector: "Energy"},
	{Ticker: "GEOX", Name: "GeoThermal Inc", Sector: "Energy"},
	{Ticker: "LTHM", Name: "LithiumCore", Sector: "Energy"},
	{Ticker: "OLGX", Name: "OilGas Exploration", Sector: "Energy"},
	{Ticker: "PWRG", Name: "PowerGrid Systems", Sector: "Energy"},
	{Ticker: "SUNX", Name: "SunMax Solar", Sector: "Energy"},
	{Ticker: "TIDX", Name: "TidalEnergy Corp", Sector: "Energy"},
	{Ticker: "VLTX", Name: "VoltageMax", Sector: "Energy"},
	{Ticker: "BRNX", Name: "BurnTech Fuels", Sector: "Energy"},
	{Ticker: "CROX", Name: "CrudeOps", Sector: "Energy"},
	{Ticker: "DSLX", Name: "DieselTech", Sector: "Energy"},
	{Ticker: "ELCX", Name: "ElectraCo", Sector: "Energy"},
	{Ticker: "FSLX", Name: "FossilTech", Sector: "Energy"},
	{Ticker: "GRNX", Name: "GreenVolt Energy", Sector: "Energy"},

	// Finance (~25)
	{Ticker: "BNKX", Name: "BankCorp Global", Sector: "Finance"},
	{Ticker: "INSF", Name: "InsureFlex", Sector: "Finance"},
	{Ticker: "FNDX", Name: "FundCore Capital", Sector: "Finance"},
	{Ticker: "CRDT", Name: "CreditLine Holdings", Sector: "Finance"},
	{Ticker: "PYMX", Name: "PayMax Fintech", Sector: "Finance"},
	{Ticker: "LNDX", Name: "LendTech Finance", Sector: "Finance"},
	{Ticker: "MRGX", Name: "MergeBank", Sector: "Finance"},
	{Ticker: "ASTM", Name: "AssetManage Corp", Sector: "Finance"},
	{Ticker: "BRKX", Name: "BrokerTech", Sector: "Finance"},
	{Ticker: "CPTL", Name: "CapitalPrime", Sector: "Finance"},
	{Ticker: "DBTX", Name: "DebtTrader", Sector: "Finance"},
	{Ticker: "EQTX", Name: "EquityVault", Sector: "Finance"},
	{Ticker: "FNCE", Name: "FinanceCorp", Sector: "Finance"},
	{Ticker: "HDGX", Name: "HedgeFund Partners", Sector: "Finance"},
	{Ticker: "IVST", Name: "InvestCore", Sector: "Finance"},
	{Ticker: "LSEX", Name: "LeaseMax", Sector: "Finance"},
	{Ticker: "MNYX", Name: "MoneyFlow", Sector: "Finance"},
	{Ticker: "PRPX", Name: "PropertyTrust REIT", Sector: "Finance"},
	{Ticker: "RSTF", Name: "RealState Finance", Sector: "Finance"},
	{Ticker: "STKX", Name: "StockBridge", Sector: "Finance"},
	{Ticker: "TRDX", Name: "TradeHouse", Sector: "Finance"},
	{Ticker: "WLTX", Name: "WealthPilot", Sector: "Finance"},
	{Ticker: "XCHX", Name: "ExchangeCore", Sector: "Finance"},
	{Ticker: "YLDX", Name: "YieldMax Income", Sector: "Finance"},
	{Ticker: "ZBND", Name: "ZeroBond Capital", Sector: "Finance"},

	// Healthcare (~25)
	{Ticker: "BMED", Name: "BioMed Research", Sector: "Healthcare"},
	{Ticker: "PHRM", Name: "PharmaCure Labs", Sector: "Healthcare"},
	{Ticker: "GNMX", Name: "GenomixBio", Sector: "Healthcare"},
	{Ticker: "HLTH", Name: "HealthCore Systems", Sector: "Healthcare"},
	{Ticker: "SRGX", Name: "SurgiTech Devices", Sector: "Healthcare"},
	{Ticker: "DNAX", Name: "DNA Analytics", Sector: "Healthcare"},
	{Ticker: "IMMX", Name: "ImmunoMax", Sector: "Healthcare"},
	{Ticker: "LABX", Name: "LabTech Diagnostics", Sector: "Healthcare"},
	{Ticker: "MEDT", Name: "MedTech Innovations", Sector: "Healthcare"},
	{Ticker: "NURO", Name: "NeuroScience Corp", Sector: "Healthcare"},
	{Ticker: "OPTX", Name: "OptiVision Health", Sector: "Healthcare"},
	{Ticker: "PATX", Name: "PathWay Therapeutics", Sector: "Healthcare"},
	{Ticker: "RADX", Name: "RadiologyAI", Sector: "Healthcare"},
	{Ticker: "THRP", Name: "TherapeuticGen", Sector: "Healthcare"},
	{Ticker: "VAXX", Name: "VaxProtect Bio", Sector: "Healthcare"},
	{Ticker: "BIOX", Name: "BioXcel Sciences", Sector: "Healthcare"},
	{Ticker: "CLNX", Name: "ClinicalTrial Corp", Sector: "Healthcare"},
	{Ticker: "DGST", Name: "DigestHealth", Sector: "Healthcare"},
	{Ticker: "EMRX", Name: "EmergeMed", Sector: "Healthcare"},
	{Ticker: "FTNS", Name: "FitnessRx", Sector: "Healthcare"},
	{Ticker: "HSPX", Name: "HospitalMax", Sector: "Healthcare"},
	{Ticker: "MDCL", Name: "MedicalCore", Sector: "Healthcare"},
	{Ticker: "ONCO", Name: "OncologyMax", Sector: "Healthcare"},
	{Ticker: "PRSX", Name: "ProstheticTech", Sector: "Healthcare"},
	{Ticker: "RGNX", Name: "RegenCell Bio", Sector: "Healthcare"},

	// Consumer (~25)
	{Ticker: "RETX", Name: "RetailMax Corp", Sector: "Consumer"},
	{Ticker: "LUXB", Name: "LuxBrand Holdings", Sector: "Consumer"},
	{Ticker: "FDBV", Name: "FoodBev Global", Sector: "Consumer"},
	{Ticker: "APRL", Name: "ApparelWorks", Sector: "Consumer"},
	{Ticker: "HMGD", Name: "HomeGoods Inc", Sector: "Consumer"},
	{Ticker: "ENTX", Name: "EntertainMax", Sector: "Consumer"},
	{Ticker: "TRVL", Name: "TravelCorp Intl", Sector: "Consumer"},
	{Ticker: "SPRT", Name: "SportGear Co", Sector: "Consumer"},
	{Ticker: "GAMX", Name: "GameVerse", Sector: "Consumer"},
	{Ticker: "AUTV", Name: "AutoVista Motors", Sector: "Consumer"},
	{Ticker: "BWRX", Name: "BrewCraft", Sector: "Consumer"},
	{Ticker: "COFX", Name: "CoffeeChain", Sector: "Consumer"},
	{Ticker: "DCOR", Name: "DecorHome", Sector: "Consumer"},
	{Ticker: "ECOM", Name: "eComMarket", Sector: "Consumer"},
	{Ticker: "FSHX", Name: "FashionHub", Sector: "Consumer"},
	{Ticker: "GRCX", Name: "GrocerMax", Sector: "Consumer"},
	{Ticker: "HTLX", Name: "HotelChain Intl", Sector: "Consumer"},
	{Ticker: "JEWX", Name: "JewelCraft Luxury", Sector: "Consumer"},
	{Ticker: "KCHX", Name: "KitchenWare Co", Sector: "Consumer"},
	{Ticker: "MLKX", Name: "MilkFarm Dairy", Sector: "Consumer"},
	{Ticker: "PETX", Name: "PetCare Plus", Sector: "Consumer"},
	{Ticker: "RSTO", Name: "RestaurantOne", Sector: "Consumer"},
	{Ticker: "SHPX", Name: "ShopDirect", Sector: "Consumer"},
	{Ticker: "TOYX", Name: "ToyWorld Inc", Sector: "Consumer"},
	{Ticker: "WINX", Name: "WineVault", Sector: "Consumer"},

	// Industrial (~25)
	{Ticker: "MTLX", Name: "MetalWorks Heavy", Sector: "Industrial"},
	{Ticker: "CNST", Name: "ConstructBuild", Sector: "Industrial"},
	{Ticker: "ARSP", Name: "AeroSpace Dynamics", Sector: "Industrial"},
	{Ticker: "DEFX", Name: "DefenseCorp", Sector: "Industrial"},
	{Ticker: "MNFX", Name: "ManufacturePro", Sector: "Industrial"},
	{Ticker: "LGST", Name: "LogisTech Supply", Sector: "Industrial"},
	{Ticker: "EQPM", Name: "EquipmentMax", Sector: "Industrial"},
	{Ticker: "CHMX", Name: "ChemicalCore", Sector: "Industrial"},
	{Ticker: "AGTX", Name: "AgriTech Farm", Sector: "Industrial"},
	{Ticker: "BLDX", Name: "BuilderMax", Sector: "Industrial"},
	{Ticker: "CRGX", Name: "CargoTrans", Sector: "Industrial"},
	{Ticker: "DLVX", Name: "DeliverFast", Sector: "Industrial"},
	{Ticker: "ENGX", Name: "EngineerCorp", Sector: "Industrial"},
	{Ticker: "FRGT", Name: "FreightLine", Sector: "Industrial"},
	{Ticker: "HVYX", Name: "HeavyMach", Sector: "Industrial"},
	{Ticker: "INFR", Name: "InfraCore Build", Sector: "Industrial"},
	{Ticker: "JTKX", Name: "JetTek Aviation", Sector: "Industrial"},
	{Ticker: "MACX", Name: "MachineryMax", Sector: "Industrial"},
	{Ticker: "NAVX", Name: "NavalCraft", Sector: "Industrial"},
	{Ticker: "PCKX", Name: "PackagePro", Sector: "Industrial"},
	{Ticker: "RLLX", Name: "RailLink Intl", Sector: "Industrial"},
	{Ticker: "STLX", Name: "SteelForge", Sector: "Industrial"},
	{Ticker: "TRNX", Name: "TransitCorp", Sector: "Industrial"},
	{Ticker: "UTLX", Name: "UtilityBuild", Sector: "Industrial"},
	{Ticker: "WLDX", Name: "WeldTech", Sector: "Industrial"},

	// Materials (~20)
	{Ticker: "GLDM", Name: "GoldMine Corp", Sector: "Materials"},
	{Ticker: "SLVR", Name: "SilverStream Mining", Sector: "Materials"},
	{Ticker: "CPPR", Name: "CopperField", Sector: "Materials"},
	{Ticker: "ALUM", Name: "AluminumCore", Sector: "Materials"},
	{Ticker: "TMBR", Name: "TimberLand Resources", Sector: "Materials"},
	{Ticker: "CNTX", Name: "CementCo", Sector: "Materials"},
	{Ticker: "PLPX", Name: "PulpMill Corp", Sector: "Materials"},
	{Ticker: "RCYL", Name: "RecycleTech", Sector: "Materials"},
	{Ticker: "CRMX", Name: "ChromeMetal", Sector: "Materials"},
	{Ticker: "FRST", Name: "ForestProducts", Sector: "Materials"},
	{Ticker: "GLSX", Name: "GlassWorks", Sector: "Materials"},
	{Ticker: "IRNX", Name: "IronOre Mining", Sector: "Materials"},
	{Ticker: "LITX", Name: "LithiumField", Sector: "Materials"},
	{Ticker: "NKLX", Name: "NickelMax", Sector: "Materials"},
	{Ticker: "PLTX", Name: "PlatinumMine", Sector: "Materials"},
	{Ticker: "RRBX", Name: "RareEarth Resources", Sector: "Materials"},
	{Ticker: "SNDX", Name: "SandStone Mining", Sector: "Materials"},
	{Ticker: "TTNX", Name: "TitaniumCore", Sector: "Materials"},
	{Ticker: "ZNCX", Name: "ZincMetal Corp", Sector: "Materials"},
	{Ticker: "CLYX", Name: "ClayMineral", Sector: "Materials"},

	// Utilities (~25)
	{Ticker: "ELGX", Name: "ElectricGrid Corp", Sector: "Utilities"},
	{Ticker: "WATR", Name: "WaterWorks Utility", Sector: "Utilities"},
	{Ticker: "GASX", Name: "GasSupply Co", Sector: "Utilities"},
	{Ticker: "NRGY", Name: "EnergyGrid", Sector: "Utilities"},
	{Ticker: "TLCM", Name: "TelecomNet", Sector: "Utilities"},
	{Ticker: "WSTX", Name: "WasteManage Corp", Sector: "Utilities"},
	{Ticker: "SWRX", Name: "SewerLine Utility", Sector: "Utilities"},
	{Ticker: "DMSX", Name: "DamSystems Hydro", Sector: "Utilities"},
	{Ticker: "BRDX", Name: "BroadBand Comm", Sector: "Utilities"},
	{Ticker: "CBLX", Name: "CableVision", Sector: "Utilities"},
	{Ticker: "FBRN", Name: "FiberOptic Net", Sector: "Utilities"},
	{Ticker: "GRDX", Name: "GridPower Inc", Sector: "Utilities"},
	{Ticker: "HTPX", Name: "HeatPump Systems", Sector: "Utilities"},
	{Ticker: "IRDX", Name: "IrrigationTech", Sector: "Utilities"},
	{Ticker: "LGTX", Name: "LightGrid", Sector: "Utilities"},
	{Ticker: "MTRX", Name: "MeterTech Smart", Sector: "Utilities"},
	{Ticker: "NUCX", Name: "NuclearPower", Sector: "Utilities"},
	{Ticker: "PIPX", Name: "PipelineUtility", Sector: "Utilities"},
	{Ticker: "RNWX", Name: "RenewGrid", Sector: "Utilities"},
	{Ticker: "SATX", Name: "SatComm Network", Sector: "Utilities"},
	{Ticker: "SMRX", Name: "SmartMeter Corp", Sector: "Utilities"},
	{Ticker: "TRFX", Name: "TrafficControl", Sector: "Utilities"},
	{Ticker: "UNDX", Name: "UnderGround Util", Sector: "Utilities"},
	{Ticker: "VLTG", Name: "VoltageControl", Sector: "Utilities"},
	{Ticker: "WRLS", Name: "WirelessGrid", Sector: "Utilities"},
}

// sectorPriceRange defines the [min, max] price range in USD for each sector.
type priceRange struct {
	min float64
	max float64
}

var sectorPriceRanges = map[string]priceRange{
	"Technology": {20, 500},
	"Energy":     {15, 200},
	"Finance":    {30, 300},
	"Healthcare": {10, 400},
	"Consumer":   {5, 150},
	"Industrial": {20, 250},
	"Materials":  {10, 100},
	"Utilities":  {15, 80},
}

// SeedStocks upserts stocks into the database.
// count limits how many stocks to seed; pass 0 or negative to seed all.
// Uses deterministic rand (seed 42) so re-runs produce identical results.
// Returns the number of stocks seeded and any error.
func SeedStocks(db *gorm.DB, count int) (int, error) {
	repo := repository.NewStockRepository(db)
	exchRepo := repository.NewExchangeRepository(db)

	exchanges, err := exchRepo.ListAll()
	if err != nil {
		return 0, fmt.Errorf("list exchanges: %w", err)
	}
	if len(exchanges) == 0 {
		return 0, fmt.Errorf("no exchanges found; seed exchanges first")
	}

	// Deterministic RNG with fixed seed for idempotent runs.
	//nolint:gosec
	rng := rand.New(rand.NewSource(42))

	defs := stockDefs
	if count > 0 && count < len(defs) {
		defs = defs[:count]
	}

	seeded := 0
	for _, def := range defs {
		exchangeID := exchanges[rng.Intn(len(exchanges))].ID

		pr := sectorPriceRanges[def.Sector]
		_ = pr.min + rng.Float64()*(pr.max-pr.min) // generate price (used for future price seeding)

		// Outstanding shares: random 1M–10B
		outstandingShares := int64(1_000_000) + rng.Int63n(9_999_000_000)

		// Dividend yield: 0.00–0.08 (6 decimal places)
		dividendYield := decimal.NewFromFloat(rng.Float64() * 0.08).Round(6)

		stock := &model.Stock{
			Ticker:            def.Ticker,
			Name:              def.Name,
			Sector:            def.Sector,
			ExchangeID:        exchangeID,
			OutstandingShares: outstandingShares,
			DividendYield:     dividendYield,
		}

		if err := repo.Upsert(stock); err != nil {
			return seeded, fmt.Errorf("upsert %s: %w", def.Ticker, err)
		}
		seeded++
	}

	return seeded, nil
}
