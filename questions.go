package main

// The "About me" questionnaire. Everything is optional; answers show up for
// other people in the event so they can pick a gift that fits.

type Question struct {
	Key         string
	Label       string
	Placeholder string
	Kind        string // "text", "area" or "select"
	Options     []string
}

type QSection struct {
	Emoji     string
	Title     string
	Questions []Question
}

var shirtSizes = []string{"XS", "S", "M", "L", "XL", "2XL", "3XL", "4XL", "Youth S", "Youth M", "Youth L"}

var questionnaire = []QSection{
	{"🎨", "Favorites", []Question{
		{Key: "colors", Label: "Favorite colors", Placeholder: "Forest green, navy, anything earthy"},
		{Key: "colors_avoid", Label: "Colors I don’t wear", Placeholder: "Neon yellow, orange"},
		{Key: "candy", Label: "Favorite candy bars & sweets", Placeholder: "Reese’s, Kit Kat, dark chocolate sea salt"},
		{Key: "snacks", Label: "Favorite snacks", Placeholder: "Salt & vinegar chips, pistachios"},
		{Key: "drinks", Label: "Favorite drinks & coffee order", Placeholder: "Oat milk latte, Earl Grey, Diet Coke"},
		{Key: "food", Label: "Favorite foods & restaurants", Placeholder: "Thai, sushi, the taco place downtown"},
		{Key: "scents", Label: "Favorite scents", Placeholder: "Vanilla, pine, fresh linen — or “no scents please”"},
		{Key: "flowers", Label: "Favorite flowers or plants", Placeholder: "Tulips, succulents (I can’t keep plants alive!)"},
	}},
	{"🎬", "Interests & entertainment", []Question{
		{Key: "hobbies", Label: "Hobbies", Placeholder: "Hiking, baking, knitting, woodworking", Kind: "area"},
		{Key: "interests", Label: "Things I’m into lately", Placeholder: "Houseplants, F1, learning Spanish", Kind: "area"},
		{Key: "tv", Label: "Favorite TV shows", Placeholder: "The Office, Severance, The Great British Bake Off"},
		{Key: "movies", Label: "Favorite movies", Placeholder: "Spirited Away, Star Wars, anything Pixar"},
		{Key: "music", Label: "Favorite music & artists", Placeholder: "Taylor Swift, 90s hip-hop, jazz"},
		{Key: "books", Label: "Favorite books, authors or genres", Placeholder: "Sci-fi, Brandon Sanderson, cookbooks"},
		{Key: "games", Label: "Video or board games I play", Placeholder: "Zelda, Catan, crosswords"},
		{Key: "sports", Label: "Sports & teams I follow", Placeholder: "Packers, Lakers, Real Madrid"},
		{Key: "collect", Label: "Things I collect", Placeholder: "Vinyl records, LEGO, enamel pins"},
	}},
	{"🛍️", "Style & shopping", []Question{
		{Key: "style", Label: "My style", Placeholder: "Cozy & casual, minimalist, sporty"},
		{Key: "stores", Label: "Favorite stores & brands", Placeholder: "Target, Patagonia, Trader Joe’s, Sephora"},
		{Key: "gift_cards", Label: "Gift cards I’d use", Placeholder: "Amazon, Starbucks, local bookstore"},
		{Key: "experiences", Label: "Experiences I’d love", Placeholder: "Concert tickets, cooking class, spa day", Kind: "area"},
	}},
	{"📏", "Sizes", []Question{
		{Key: "size_shirt", Label: "T-shirt size", Kind: "select", Options: shirtSizes},
		{Key: "size_sweater", Label: "Sweater / hoodie size", Kind: "select", Options: shirtSizes},
		{Key: "size_pants", Label: "Pants size", Placeholder: "32×30, women’s 8, M"},
		{Key: "size_shoe", Label: "Shoe size", Placeholder: "US men’s 10.5, women’s 8 wide"},
		{Key: "size_socks", Label: "Sock size", Placeholder: "L (shoe 9–12)"},
		{Key: "size_other", Label: "Other sizes", Placeholder: "Ring 7, hat L/XL, dress 6, bra 34C"},
	}},
	{"💡", "Good to know", []Question{
		{Key: "allergies", Label: "Allergies or diet", Placeholder: "Nut allergy, vegetarian, no caffeine"},
		{Key: "have_plenty", Label: "I already have plenty of…", Placeholder: "Mugs, candles, socks with jokes on them"},
		{Key: "wanting", Label: "Something I’ve been wanting to try", Placeholder: "Pottery, a nice chef’s knife, rock climbing", Kind: "area"},
		{Key: "notes", Label: "Anything else?", Placeholder: "I love handmade gifts! Practical > decorative.", Kind: "area"},
	}},
}

var questionCount = func() int {
	n := 0
	for _, s := range questionnaire {
		n += len(s.Questions)
	}
	return n
}()

var questionKeys = func() map[string]Question {
	m := map[string]Question{}
	for _, s := range questionnaire {
		for _, q := range s.Questions {
			m[q.Key] = q
		}
	}
	return m
}()

// sectionAnswered reports whether any question in a section has an answer.
func sectionAnswered(answers map[string]string, s QSection) bool {
	for _, q := range s.Questions {
		if answers[q.Key] != "" {
			return true
		}
	}
	return false
}
